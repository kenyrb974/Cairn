//go:build unix

package update

import (
	"fmt"
	"os"
	"syscall"
)

// RootOnly refuses a folder that someone else than root may write to: what
// it holds becomes the program of the service.
func RootOnly(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode().Perm()&0o022 != 0 || st.Uid != 0 {
		return fmt.Errorf("%s doit être un dossier de root, où personne d'autre ne peut écrire", dir)
	}
	return nil
}
