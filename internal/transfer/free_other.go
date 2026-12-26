//go:build !linux && !windows

package transfer

func freeSpace(string) (int64, bool) { return 0, false }
