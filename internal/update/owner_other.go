//go:build !unix

package update

import "errors"

func RootOnly(string) error { return errors.New("not for this system") }
