//go:build !linux && !windows

package cli

import (
	"errors"
	"os"
)

// hideInput is not written for this system.
func hideInput(f *os.File) (func(), error) {
	if st, err := f.Stat(); err == nil && st.Mode()&os.ModeCharDevice == 0 {
		return func() {}, nil
	}
	return nil, errors.New("not supported")
}
