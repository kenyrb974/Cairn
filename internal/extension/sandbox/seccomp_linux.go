package sandbox

import (
	"runtime"

	"golang.org/x/sys/unix"
)

// seccompArch are the architectures whose system call numbers are known
// to match this list.
var seccompArch = map[string]uint32{"amd64": unix.AUDIT_ARCH_X86_64, "arm64": unix.AUDIT_ARCH_AARCH64}

// denied are refused with EPERM. The list closes the ways out of an
// extension (network, other processes, permissions of files, which
// Landlock does not cover) and the parts of the kernel most often attacked.
// The rest stays open: runtimes differ too much for a list of what is allowed.
var denied = append([]uint32{
	unix.SYS_SOCKET, unix.SYS_IO_URING_SETUP, unix.SYS_IO_URING_ENTER, unix.SYS_IO_URING_REGISTER, // io_uring opens sockets without socket()

	unix.SYS_PTRACE, unix.SYS_PROCESS_VM_READV, unix.SYS_PROCESS_VM_WRITEV, unix.SYS_PROCESS_MADVISE, unix.SYS_KCMP,
	unix.SYS_PIDFD_OPEN, unix.SYS_PIDFD_GETFD, unix.SYS_PIDFD_SEND_SIGNAL, unix.SYS_TKILL,
	unix.SYS_SETPRIORITY, unix.SYS_IOPRIO_SET, unix.SYS_SCHED_SETPARAM, unix.SYS_SCHED_SETSCHEDULER, unix.SYS_SCHED_SETATTR, unix.SYS_SCHED_SETAFFINITY,
	unix.SYS_MIGRATE_PAGES, unix.SYS_MOVE_PAGES,

	unix.SYS_FCHMOD, unix.SYS_FCHMODAT, unix.SYS_FCHMODAT2, unix.SYS_FCHOWN, unix.SYS_FCHOWNAT, unix.SYS_UTIMENSAT,
	unix.SYS_SETXATTR, unix.SYS_LSETXATTR, unix.SYS_FSETXATTR, unix.SYS_REMOVEXATTR, unix.SYS_LREMOVEXATTR, unix.SYS_FREMOVEXATTR,
	unix.SYS_TRUNCATE, // Landlock only covers it from Linux 6.2

	unix.SYS_SHMGET, unix.SYS_SHMAT, unix.SYS_SHMCTL, unix.SYS_MSGGET, unix.SYS_MSGSND, unix.SYS_MSGRCV, unix.SYS_MSGCTL,
	unix.SYS_SEMGET, unix.SYS_SEMOP, unix.SYS_SEMCTL, unix.SYS_SEMTIMEDOP, unix.SYS_MQ_OPEN, unix.SYS_MQ_UNLINK, // shared by every process of the account

	unix.SYS_MOUNT, unix.SYS_UMOUNT2, unix.SYS_PIVOT_ROOT, unix.SYS_CHROOT, unix.SYS_UNSHARE, unix.SYS_SETNS,
	unix.SYS_OPEN_TREE, unix.SYS_MOVE_MOUNT, unix.SYS_FSOPEN, unix.SYS_FSCONFIG, unix.SYS_FSMOUNT, unix.SYS_FSPICK, unix.SYS_MOUNT_SETATTR,
	unix.SYS_OPEN_BY_HANDLE_AT, unix.SYS_NAME_TO_HANDLE_AT, unix.SYS_QUOTACTL, unix.SYS_FANOTIFY_INIT, unix.SYS_INOTIFY_ADD_WATCH,
	unix.SYS_BPF, unix.SYS_PERF_EVENT_OPEN, unix.SYS_USERFAULTFD, unix.SYS_KEYCTL, unix.SYS_ADD_KEY, unix.SYS_REQUEST_KEY,
	unix.SYS_INIT_MODULE, unix.SYS_FINIT_MODULE, unix.SYS_DELETE_MODULE, unix.SYS_KEXEC_LOAD, unix.SYS_KEXEC_FILE_LOAD,
	unix.SYS_REBOOT, unix.SYS_SWAPON, unix.SYS_SWAPOFF, unix.SYS_ACCT, unix.SYS_SYSLOG, unix.SYS_VHANGUP, unix.SYS_PERSONALITY,
	unix.SYS_SETTIMEOFDAY, unix.SYS_CLOCK_SETTIME, unix.SYS_CLOCK_ADJTIME, unix.SYS_ADJTIMEX, unix.SYS_SETHOSTNAME, unix.SYS_SETDOMAINNAME,
}, deniedArch...)

// selfOnly take a pid first: only the program's own is accepted (it keeps
// the launcher's pid), or 0 when zero is true.
var selfOnly = []struct {
	nr   uint32
	zero bool
}{
	{unix.SYS_KILL, false}, // 0 would be the whole process group
	{unix.SYS_TGKILL, false},
	{unix.SYS_RT_SIGQUEUEINFO, false},
	{unix.SYS_RT_TGSIGQUEUEINFO, false},
	{unix.SYS_PRLIMIT64, true}, // other processes of the account, Cairn included
}

// Offsets in struct seccomp_data (little endian).
const (
	offNr   = 0
	offArch = 4
	offArg0 = 16
)

// buildFilter makes the BPF program of a process whose pid is given.
func buildFilter(pid int) []unix.SockFilter {
	load := func(off uint32) unix.SockFilter {
		return unix.SockFilter{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: off}
	}
	ret := func(v uint32) unix.SockFilter { return unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: v} }
	jump := func(op uint16, k uint32, yes, no uint8) unix.SockFilter {
		return unix.SockFilter{Code: unix.BPF_JMP | op | unix.BPF_K, Jt: yes, Jf: no, K: k}
	}
	const (
		allow = unix.SECCOMP_RET_ALLOW
		kill  = unix.SECCOMP_RET_KILL_PROCESS
	)
	eperm := uint32(unix.SECCOMP_RET_ERRNO) | uint32(unix.EPERM)
	enosys := uint32(unix.SECCOMP_RET_ERRNO) | uint32(unix.ENOSYS)

	f := []unix.SockFilter{
		load(offArch),
		jump(unix.BPF_JEQ, seccompArch[runtime.GOARCH], 1, 0),
		ret(kill), // 32-bit calls have other numbers
		load(offNr),
	}
	if runtime.GOARCH == "amd64" { // x32 calls
		f = append(f, jump(unix.BPF_JGE, 0x40000000, 0, 1), ret(kill))
	}
	for _, nr := range denied {
		f = append(f, jump(unix.BPF_JEQ, nr, 0, 1), ret(eperm))
	}
	// clone3 hides its flags behind a pointer: refused as if the kernel were
	// old, and libraries fall back to clone, where only threads pass.
	f = append(f,
		jump(unix.BPF_JEQ, unix.SYS_CLONE3, 0, 1), ret(enosys),
		jump(unix.BPF_JEQ, unix.SYS_CLONE, 0, 4),
		load(offArg0),
		jump(unix.BPF_JSET, unix.CLONE_THREAD, 0, 1),
		ret(allow),
		ret(eperm),
	)
	for _, c := range selfOnly {
		zero := uint32(pid)
		if c.zero {
			zero = 0
		}
		f = append(f,
			jump(unix.BPF_JEQ, c.nr, 0, 5),
			load(offArg0),
			jump(unix.BPF_JEQ, uint32(pid), 1, 0),
			jump(unix.BPF_JEQ, zero, 0, 1),
			ret(allow),
			ret(eperm),
		)
	}
	return append(f, ret(allow))
}
