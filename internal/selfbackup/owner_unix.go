//go:build unix

package selfbackup

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// ownLike gives path, and what it holds, to the owner of like, or of the
// folder it goes in. Only root can and needs to: otherwise the account of
// Cairn could not read what was restored for it.
func ownLike(path, like string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	st, err := os.Stat(like)
	if err != nil {
		if st, err = os.Stat(filepath.Dir(like)); err != nil {
			return err
		}
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	return filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := os.Lchown(p, int(s.Uid), int(s.Gid)); err != nil {
			return err
		}
		// A file of root is read by Cairn through its group (/etc/cairn).
		if s.Uid == 0 && s.Gid != 0 && d.Type().IsRegular() {
			return os.Chmod(p, 0o640)
		}
		return nil
	})
}
