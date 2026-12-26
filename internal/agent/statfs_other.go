//go:build !linux

package agent

import "errors"

func statfs(string) (used, avail int64, err error) { return 0, 0, errors.New("not supported") }
