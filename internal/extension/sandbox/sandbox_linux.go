package sandbox

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Check reports how a program would be held here, and why not better.
func Check() (Level, error) {
	if os.Geteuid() == 0 {
		return LimitsOnly, fmt.Errorf("%w : Cairn tourne en root. Lance-le avec un compte de service", ErrNotConfined)
	}
	if _, ok := seccompArch[runtime.GOARCH]; !ok {
		return LimitsOnly, fmt.Errorf("%w : processeur %s non pris en charge", ErrNotConfined, runtime.GOARCH)
	}
	abi, err := landlockABI()
	if err != nil {
		return LimitsOnly, fmt.Errorf("%w : Landlock indisponible (%v). Il faut Linux 5.13 ou plus récent, et que systemd ou le conteneur autorise ses appels", ErrNotConfined, err)
	}
	if abi < 1 {
		return LimitsOnly, ErrNotConfined
	}
	return Confined, nil
}

func landlockABI() (int, error) {
	v, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 {
		return 0, errno
	}
	return int(v), nil
}

// launchSpec travels to the launcher in its arguments. Nothing in it is
// secret: other accounts can see arguments.
type launchSpec struct {
	Path     string   `json:"path"`
	Args     []string `json:"args"`
	Dir      string   `json:"dir"`
	Read     []string `json:"read"`
	Memory   int64    `json:"memory"`
	Confined bool     `json:"confined"`
}

// Start runs the program. It never runs as root, and only runs without
// confinement when s.Unconfined says so.
func Start(s Spec) (*Process, error) {
	level, err := Check()
	if os.Geteuid() == 0 {
		return nil, err
	}
	if err != nil && !s.Unconfined {
		return nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(launchSpec{s.Path, s.Args, s.Dir, s.ReadPaths, s.MemoryBytes, level == Confined})
	if err != nil {
		return nil, err
	}
	p := &Process{Level: level, done: make(chan struct{})}
	p.cmd = exec.Command(self, LaunchArg, base64.StdEncoding.EncodeToString(raw))
	p.cmd.Dir = s.Dir
	p.cmd.Env = append([]string{}, s.Env...) // never nil: nil would copy Cairn's
	p.cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid:   true, // Ctrl-C in a terminal goes to Cairn, which stops its extensions in order
		Pdeathsig: syscall.SIGKILL,
	}
	closeChild, err := p.pipes()
	if err != nil {
		return nil, err
	}
	started := make(chan error, 1)
	go func() {
		// Pdeathsig follows the thread that started the program: this one
		// stays until the program ends.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		err := p.cmd.Start()
		closeChild()
		started <- err
		if err != nil {
			return
		}
		p.err = p.cmd.Wait()
		close(p.done)
	}()
	if err := <-started; err != nil {
		p.closePipes()
		return nil, err
	}
	return p, nil
}

// Kill ends the program at once. It cannot have children (see seccomp),
// but without confinement it can: the whole group goes.
func (p *Process) Kill() {
	select {
	case <-p.done: // the pid may already belong to someone else
		return
	default:
	}
	_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	_ = p.cmd.Process.Kill()
}

const clockTick = 100 // USER_HZ, the same on every Linux architecture Cairn supports

func (p *Process) Usage() (Usage, error) {
	select {
	case <-p.done:
		return Usage{}, os.ErrProcessDone
	default:
	}
	dir := "/proc/" + strconv.Itoa(p.cmd.Process.Pid)
	status, err := os.ReadFile(dir + "/status")
	if err != nil {
		return Usage{}, err
	}
	stat, err := os.ReadFile(dir + "/stat")
	if err != nil {
		return Usage{}, err
	}
	_, after, ok := bytes.Cut(stat, []byte(") ")) // the name, in brackets, may hold spaces
	if i := bytes.LastIndex(stat, []byte(") ")); ok && i >= 0 {
		after = stat[i+2:]
	}
	f := bytes.Fields(after)
	mem, ok := memoryOf(status)
	if !ok || len(f) < 13 {
		return Usage{}, errors.New("/proc illisible")
	}
	num := func(b []byte) int64 { n, _ := strconv.ParseInt(string(b), 10, 64); return n }
	ticks := num(f[11]) + num(f[12]) // utime, stime
	return Usage{MemoryBytes: mem, CPU: time.Duration(ticks) * time.Second / clockTick}, nil
}

// memoryOf counts what a program allocated, shared or not. The files it maps,
// its libraries first, do not count: others use them too.
func memoryOf(status []byte) (total int64, ok bool) {
	for l := range bytes.Lines(status) {
		name, value, _ := bytes.Cut(l, []byte(":"))
		if n := string(name); n != "RssAnon" && n != "RssShmem" {
			continue
		}
		f := bytes.Fields(value)
		if len(f) == 0 {
			return 0, false
		}
		kb, err := strconv.ParseInt(string(f[0]), 10, 64)
		if err != nil {
			return 0, false
		}
		total, ok = total+kb<<10, true
	}
	return total, ok
}

// --- launcher ----------------------------------------------------------------

// Launch gives up this process's rights and becomes the program. It only
// returns by ending the process.
func Launch(args []string) {
	err := launch(args)
	fmt.Fprintln(os.Stderr, "cairn: isolation impossible, extension non lancée :", err)
	os.Exit(126)
}

func launch(args []string) error {
	if len(args) != 1 {
		return errors.New("arguments inattendus")
	}
	raw, err := base64.StdEncoding.DecodeString(args[0])
	if err != nil {
		return err
	}
	var s launchSpec
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	// Everything below applies to this thread, which then becomes the program.
	runtime.LockOSThread()
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("no_new_privs: %w", err)
	}
	argv := append([]string{s.Path}, s.Args...)
	argv0, err := syscall.BytePtrFromString(s.Path)
	if err != nil {
		return err
	}
	argvp, err := syscall.SlicePtrFromStrings(argv)
	if err != nil {
		return err
	}
	envp, err := syscall.SlicePtrFromStrings(os.Environ())
	if err != nil {
		return err
	}
	if s.Confined {
		if err := restrictFiles(s); err != nil {
			return fmt.Errorf("landlock: %w", err)
		}
	}
	filter := buildFilter(os.Getpid())
	// The kernel's own memory limit is looser than the one Cairn checks
	// every second: it stops a sudden jump. Runtimes reserve more than they
	// use.
	lim := func(res int, n uint64) error {
		return unix.Setrlimit(res, &unix.Rlimit{Cur: n, Max: n})
	}
	if err := errors.Join(lim(unix.RLIMIT_CORE, 0), lim(unix.RLIMIT_NOFILE, 256), lim(unix.RLIMIT_FSIZE, 0), lim(unix.RLIMIT_MEMLOCK, 0),
		unix.Setpriority(unix.PRIO_PROCESS, 0, 10)); err != nil {
		return fmt.Errorf("limites: %w", err)
	}
	if s.Memory > 0 {
		if err := lim(unix.RLIMIT_DATA, uint64(s.Memory)+512<<20); err != nil {
			return fmt.Errorf("limites: %w", err)
		}
	}
	if s.Confined {
		prog := unix.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]}
		if _, _, errno := unix.RawSyscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, 0, uintptr(unsafe.Pointer(&prog))); errno != 0 {
			return fmt.Errorf("seccomp: %w", errno)
		}
	}
	_, _, errno := syscall.RawSyscall(syscall.SYS_EXECVE, uintptr(unsafe.Pointer(argv0)), uintptr(unsafe.Pointer(&argvp[0])), uintptr(unsafe.Pointer(&envp[0])))
	return fmt.Errorf("%s: %w", s.Path, errno)
}

// systemRead is what programs and interpreters need from the system. No
// home folder, no /etc as a whole, no /proc, no /run (Docker's socket).
var systemRead = []string{
	"/usr", "/lib", "/lib64", "/bin",
	"/etc/ld.so.cache", "/etc/ssl/certs", "/etc/ssl/openssl.cnf", "/etc/localtime", "/etc/alternatives",
	"/dev/zero", "/dev/urandom", "/dev/random",
}

func restrictFiles(s launchSpec) error {
	abi, err := landlockABI()
	if err != nil {
		return err
	}
	const read = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR
	attr := unix.LandlockRulesetAttr{Handled_access_fs: read | unix.LANDLOCK_ACCESS_FS_WRITE_FILE |
		unix.LANDLOCK_ACCESS_FS_REMOVE_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_DIR | unix.LANDLOCK_ACCESS_FS_MAKE_REG |
		unix.LANDLOCK_ACCESS_FS_MAKE_SOCK | unix.LANDLOCK_ACCESS_FS_MAKE_FIFO | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK | unix.LANDLOCK_ACCESS_FS_MAKE_SYM}
	size := unsafe.Sizeof(attr.Handled_access_fs)
	if abi >= 2 {
		attr.Handled_access_fs |= unix.LANDLOCK_ACCESS_FS_REFER
	}
	if abi >= 3 {
		attr.Handled_access_fs |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	if abi >= 4 { // seccomp already refuses sockets; twice is better
		attr.Handled_access_net = unix.LANDLOCK_ACCESS_NET_BIND_TCP | unix.LANDLOCK_ACCESS_NET_CONNECT_TCP
		size += unsafe.Sizeof(attr.Handled_access_net)
	}
	if abi >= 5 {
		attr.Handled_access_fs |= unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	}
	if abi >= 6 {
		attr.Scoped = unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET | unix.LANDLOCK_SCOPE_SIGNAL
		size += unsafe.Sizeof(attr.Scoped)
	}
	fd, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), size, 0)
	if errno != 0 {
		return errno
	}
	defer unix.Close(int(fd))
	allow := func(path string, access uint64) error {
		p, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		defer unix.Close(p)
		var st unix.Stat_t
		if err := unix.Fstat(p, &st); err != nil {
			return err
		}
		if st.Mode&unix.S_IFMT != unix.S_IFDIR {
			access &^= unix.LANDLOCK_ACCESS_FS_READ_DIR
		}
		rule := unix.LandlockPathBeneathAttr{Allowed_access: access, Parent_fd: int32(p)}
		if _, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, fd, unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&rule)), 0, 0, 0); errno != 0 {
			return fmt.Errorf("%s: %w", path, errno)
		}
		return nil
	}
	if err := allow(s.Dir, read); err != nil {
		return err
	}
	for _, p := range s.Read {
		if err := allow(p, read); err != nil {
			return err
		}
	}
	for _, p := range systemRead {
		if err := allow(p, read); err != nil && !errors.Is(err, unix.ENOENT) && !errors.Is(err, unix.EACCES) {
			return err
		}
	}
	if err := allow("/dev/null", read|unix.LANDLOCK_ACCESS_FS_WRITE_FILE); err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	if _, _, errno := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, fd, 0, 0); errno != 0 {
		return errno
	}
	return nil
}

// Interpreter finds an interpreter and what it needs to read.
func Interpreter(name string) (path string, read []string, err error) {
	path, err = exec.LookPath(name)
	if err != nil {
		return "", nil, fmt.Errorf("%s n'est pas installé sur cette machine", name)
	}
	if path, err = filepath.EvalSymlinks(path); err != nil {
		return "", nil, err
	}
	// bin/node -> its lib folder is next to bin. System folders are
	// readable already; / never is.
	if home := filepath.Dir(filepath.Dir(path)); filepath.Base(filepath.Dir(path)) == "bin" && home != "/" && home != "/usr" && home != "/usr/local" {
		read = append(read, home)
	}
	return path, read, nil
}
