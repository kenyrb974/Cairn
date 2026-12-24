package sandbox

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Check: a job object limits resources, but nothing closes the files and
// the network of the account that runs Cairn.
func Check() (Level, error) {
	return LimitsOnly, fmt.Errorf("%w : sous Windows, Cairn limite sa mémoire mais ne protège ni les fichiers ni le réseau", ErrNotConfined)
}

func Start(s Spec) (*Process, error) {
	if _, err := Check(); err != nil && !s.Unconfined {
		return nil, err
	}
	job, err := newJob(s.MemoryBytes)
	if err != nil {
		return nil, err
	}
	p := &Process{Level: LimitsOnly, done: make(chan struct{})}
	p.cmd = exec.Command(s.Path, s.Args...)
	p.cmd.Dir = s.Dir
	p.cmd.Env = append(systemEnv(), s.Env...)
	// Suspended until it is in the job: it cannot start anything before.
	p.cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true,
		CreationFlags: windows.CREATE_SUSPENDED | windows.CREATE_NEW_PROCESS_GROUP | windows.BELOW_NORMAL_PRIORITY_CLASS}
	closeChild, err := p.pipes()
	if err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	err = p.cmd.Start()
	closeChild()
	if err != nil {
		p.closePipes()
		windows.CloseHandle(job)
		return nil, err
	}
	if err := p.joinJob(job); err != nil {
		p.cmd.Process.Kill()
		p.cmd.Wait()
		p.closePipes()
		windows.CloseHandle(job)
		return nil, err
	}
	go func() {
		p.err = p.cmd.Wait()
		close(p.done)
		windows.CloseHandle(job) // ends what is left in it
	}()
	return p, nil
}

// systemEnv copies what Windows itself needs, and more when asked, but
// nothing of Cairn's. Without SYSTEMROOT programs do not start; without
// SYSTEMDRIVE and PROGRAMDATA some system libraries create a folder really
// named "%SystemDrive%" where they are, here among the extension's files.
func systemEnv(more ...string) (env []string) {
	for _, k := range append([]string{"SYSTEMROOT", "SYSTEMDRIVE", "PROGRAMDATA"}, more...) {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func newJob(memory int64) (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("job: %w", err)
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS | windows.JOB_OBJECT_LIMIT_DIE_ON_UNHANDLED_EXCEPTION
	info.BasicLimitInformation.ActiveProcessLimit = 1
	if memory > 0 { // looser than the limit Cairn checks: runtimes reserve more than they use
		info.BasicLimitInformation.LimitFlags |= windows.JOB_OBJECT_LIMIT_JOB_MEMORY
		info.JobMemoryLimit = uintptr(memory + 512<<20)
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return 0, fmt.Errorf("job: %w", err)
	}
	return job, nil
}

func (p *Process) joinJob(job windows.Handle) error {
	pid := uint32(p.cmd.Process.Pid)
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return fmt.Errorf("job: %w", err)
	}
	defer windows.CloseHandle(h)
	if err := windows.AssignProcessToJobObject(job, h); err != nil {
		return fmt.Errorf("job: %w", err)
	}
	// exec.Cmd does not keep the thread handle: find the only thread.
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return fmt.Errorf("job: %w", err)
	}
	defer windows.CloseHandle(snap)
	te := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err = windows.Thread32First(snap, &te); err == nil; err = windows.Thread32Next(snap, &te) {
		if te.OwnerProcessID != pid {
			continue
		}
		th, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, te.ThreadID)
		if err != nil {
			return fmt.Errorf("job: %w", err)
		}
		defer windows.CloseHandle(th)
		if _, err := windows.ResumeThread(th); err != nil {
			return fmt.Errorf("job: %w", err)
		}
		return nil
	}
	return fmt.Errorf("job: programme introuvable après son lancement")
}

func (p *Process) Kill() { p.cmd.Process.Kill() }

type memoryCounters struct { // PROCESS_MEMORY_COUNTERS_EX
	cb, pageFaultCount                                 uint32
	peakWorkingSet, workingSet                         uintptr
	quotaPeakPaged, quotaPaged, quotaPeakNon, quotaNon uintptr
	pagefileUsage, peakPagefileUsage, privateUsage     uintptr
}

var getProcessMemoryInfo = windows.NewLazySystemDLL("psapi.dll").NewProc("GetProcessMemoryInfo")

func (p *Process) Usage() (Usage, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_VM_READ, false, uint32(p.cmd.Process.Pid))
	if err != nil {
		return Usage{}, err
	}
	defer windows.CloseHandle(h)
	var c, e, k, u windows.Filetime
	if err := windows.GetProcessTimes(h, &c, &e, &k, &u); err != nil {
		return Usage{}, err
	}
	var m memoryCounters
	m.cb = uint32(unsafe.Sizeof(m))
	if r, _, err := getProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&m)), uintptr(m.cb)); r == 0 {
		return Usage{}, err
	}
	ticks := func(f windows.Filetime) int64 { return int64(f.HighDateTime)<<32 | int64(f.LowDateTime) }
	return Usage{MemoryBytes: int64(m.privateUsage), CPU: time.Duration(ticks(k)+ticks(u)) * 100}, nil
}

// Launch is only used on Linux.
func Launch([]string) { os.Exit(126) }

// Interpreter finds an interpreter. The usual Python of Windows is only
// called "python".
func Interpreter(name string) (string, []string, error) {
	names := []string{name}
	if name == "python3" {
		names = append(names, "python")
	}
	env := systemEnv("PATH", "TEMP", "TMP", "USERPROFILE", "APPDATA", "LOCALAPPDATA")
	path, err := findInterpreter(names, filepath.SplitList(os.Getenv("PATH")), env)
	return path, nil, err
}
