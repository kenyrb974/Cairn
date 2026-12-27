//go:build !linux && !windows

package agent

import "errors"

func (*Reader) adapt() error { return errors.New("the agent only runs on Linux and Windows") }
