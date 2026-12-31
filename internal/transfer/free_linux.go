package transfer

import "golang.org/x/sys/unix"

// FreeSpace is what an ordinary program may still write on a disk; false:
// unknown.
func FreeSpace(dir string) (int64, bool) {
	var s unix.Statfs_t
	if err := unix.Statfs(dir, &s); err != nil {
		return 0, false
	}
	return int64(s.Bavail) * int64(s.Bsize), true
}
