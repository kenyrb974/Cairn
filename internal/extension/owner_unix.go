//go:build unix

package extension

import (
	"fmt"
	"os"
	"syscall"
)

// sameOwner refuses to write as another account than the one that owns the
// folder: `cairn web` could not read or remove what a command run as root
// leaves there.
func sameOwner(dir string) error {
	st, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if s, ok := st.Sys().(*syscall.Stat_t); ok && int(s.Uid) != os.Geteuid() {
		return fmt.Errorf("%s appartient à un autre compte : lance la commande avec celui de Cairn (par exemple sudo -u cairn)", dir)
	}
	return nil
}
