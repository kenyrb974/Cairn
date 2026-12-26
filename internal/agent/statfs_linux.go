package agent

import "golang.org/x/sys/unix"

// statfs counts like df: avail is what an ordinary account can still use.
func statfs(path string) (used, avail int64, err error) {
	var s unix.Statfs_t
	if err := unix.Statfs(path, &s); err != nil {
		return 0, 0, err
	}
	size := int64(s.Bsize)
	return int64(s.Blocks-s.Bfree) * size, int64(s.Bavail) * size, nil
}
