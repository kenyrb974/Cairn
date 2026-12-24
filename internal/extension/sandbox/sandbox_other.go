//go:build !linux && !windows

package sandbox

import (
	"fmt"
	"os"
	"runtime"
)

type platformProcess struct{}

// Check: no confinement has been written for this system.
func Check() (Level, error) {
	return LimitsOnly, fmt.Errorf("%w : %s n'est pas pris en charge", ErrNotConfined, runtime.GOOS)
}

func Start(Spec) (*Process, error) { _, err := Check(); return nil, err }

func (p *Process) Kill() { p.cmd.Process.Kill() }

func (p *Process) Usage() (Usage, error) { return Usage{}, os.ErrProcessDone }

func Launch([]string) { os.Exit(126) }

func Interpreter(name string) (string, []string, error) { return name, nil, nil }
