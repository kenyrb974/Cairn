package sandbox

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == LaunchArg {
		Launch(os.Args[2:])
	}
	os.Exit(m.Run())
}

func needSandbox(t *testing.T) {
	if _, err := Check(); err != nil {
		if os.Getenv("CAIRN_TEST_SANDBOX") == "required" {
			t.Fatal(err)
		}
		t.Skip(err)
	}
}

// TestRawSystemCalls calls the kernel directly, as an attacker would,
// around what Go and the libraries do.
func TestRawSystemCalls(t *testing.T) {
	needSandbox(t)
	python, read, err := Interpreter("python3")
	if err != nil {
		t.Skip(err)
	}
	victim := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(victim, []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	script := `
import ctypes, os, sys
libc = ctypes.CDLL(None, use_errno=True)
parent, victim = int(sys.argv[1]), sys.argv[2].encode()
def call(name, nr, *args):
    ctypes.set_errno(0)
    r = libc.syscall(nr, *args)
    if name == "fork" and r == 0: os._exit(0)
    print(name, "errno", ctypes.get_errno() if r == -1 else "NONE", flush=True)
buf = ctypes.create_string_buffer(256)
nrs = {n: int(v) for n, v in (a.split("=") for a in sys.argv[3:])}
call("socket", nrs["socket"], 2, 1, 0)
call("io_uring", nrs["io_uring"], 1, buf)
call("clone3", nrs["clone3"], buf, 88)
call("clone", nrs["clone"], 17, 0, 0, 0, 0)
call("unshare", nrs["unshare"], 0x10000000)
call("ptrace", nrs["ptrace"], 16, parent, 0, 0)
call("kill-parent", nrs["kill"], parent, 0)
call("kill-all", nrs["kill"], -1, 0)
call("kill-group", nrs["kill"], 0, 0)
call("tgkill", nrs["tgkill"], parent, parent, 0)
call("tkill", nrs["tkill"], parent, 0)
call("prlimit-parent", nrs["prlimit"], parent, 7, 0, buf)
call("pidfd_open", nrs["pidfd_open"], parent, 0)
call("truncate", nrs["truncate"], victim, 0)
call("shmget", nrs["shmget"], 1234, 4096, 0o1666)
call("bpf", nrs["bpf"], 0, buf, 48)
call("own-kill", nrs["kill"], os.getpid(), 0)
call("own-prlimit", nrs["prlimit"], 0, 7, 0, buf)
`
	if err := os.WriteFile(filepath.Join(dir, "s.py"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{filepath.Join(dir, "s.py"), strconv.Itoa(os.Getpid()), victim}
	for n, nr := range map[string]int{"socket": unix.SYS_SOCKET, "io_uring": unix.SYS_IO_URING_SETUP, "clone3": unix.SYS_CLONE3, "clone": unix.SYS_CLONE,
		"unshare": unix.SYS_UNSHARE, "ptrace": unix.SYS_PTRACE, "kill": unix.SYS_KILL, "tgkill": unix.SYS_TGKILL, "tkill": unix.SYS_TKILL,
		"prlimit": unix.SYS_PRLIMIT64, "pidfd_open": unix.SYS_PIDFD_OPEN, "truncate": unix.SYS_TRUNCATE, "shmget": unix.SYS_SHMGET, "bpf": unix.SYS_BPF} {
		args = append(args, n+"="+strconv.Itoa(nr))
	}
	p, err := Start(Spec{Path: python, Args: args, Dir: dir, ReadPaths: read, MemoryBytes: 128 << 20})
	if err != nil {
		t.Fatal(err)
	}
	defer p.closePipes()
	out, _ := io.ReadAll(p.Stdout)
	errOut, _ := io.ReadAll(p.Stderr)
	<-p.Done()
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 18 {
		t.Fatalf("%v\n%s\n%s", p.Err(), out, errOut)
	}
	for _, l := range lines {
		name, _, _ := strings.Cut(l, " ")
		want := name + " errno 1" // EPERM
		switch name {
		case "clone3":
			want = "clone3 errno 38" // ENOSYS
		case "own-kill", "own-prlimit":
			want = name + " errno NONE"
		}
		if l != want {
			t.Errorf("got %q, want %q", l, want)
		}
	}
	if b, _ := os.ReadFile(victim); string(b) != "content" {
		t.Error("the file was cut")
	}
}

// TestDiesWithCairn: when Cairn is killed, nothing asks the program to
// stop, and it must not stay.
func TestDiesWithCairn(t *testing.T) {
	needSandbox(t)
	if os.Getenv("SANDBOX_CHILD") == "1" {
		p, err := Start(Spec{Path: "/bin/sleep", Args: []string{"60"}, Dir: t.TempDir(), MemoryBytes: 64 << 20})
		if err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(os.Getenv("SANDBOX_PID"), []byte(strconv.Itoa(p.Pid())), 0o600)
		time.Sleep(time.Minute)
		return
	}
	pidFile := filepath.Join(t.TempDir(), "pid")
	cmd := exec.Command(os.Args[0], "-test.run", "^TestDiesWithCairn$")
	cmd.Env = append(os.Environ(), "SANDBOX_CHILD=1", "SANDBOX_PID="+pidFile)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var pid int
	for range 500 {
		if b, err := os.ReadFile(pidFile); err == nil && len(b) > 0 {
			pid, _ = strconv.Atoi(string(b))
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("the program did not start")
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	for range 500 {
		raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil || strings.Contains(string(raw), ") Z ") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("the program outlived Cairn")
}

func TestMemoryOf(t *testing.T) {
	const status = "Name:\tx\nVmRSS:\t   900 kB\nRssAnon:\t     100 kB\nRssFile:\t     500 kB\nRssShmem:\t     300 kB\n"
	if n, ok := memoryOf([]byte(status)); !ok || n != 400<<10 {
		t.Errorf("%d %v", n, ok)
	}
	if _, ok := memoryOf([]byte("Name:\tx\n")); ok {
		t.Error("nothing is taken for zero")
	}
}
