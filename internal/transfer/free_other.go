//go:build !linux && !windows

package transfer

// FreeSpace is what an ordinary program may still write on a disk; false:
// unknown.
func FreeSpace(string) (int64, bool) { return 0, false }
