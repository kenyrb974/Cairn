// Package sandbox starts a program with as few rights as the platform
// allows. A separate process is not an isolation by itself: it runs under
// the same account as Cairn and could read its memory and its files.
//
// On Linux, Cairn starts itself again as a launcher (see Launch) which
// gives up its rights, then becomes the program:
//   - Landlock: reads its own folder and the system libraries, writes
//     nothing, cannot look at other processes;
//   - seccomp: no socket, no new process, no change to other processes,
//     and none of the system calls that kernel attacks go through;
//   - resource limits, and the end of the program when Cairn ends.
//
// On Windows the program runs in an AppContainer of its own, without any
// capability: it reads its own folder and what Windows opens to every
// application ("Windows" and "Program Files"), writes nothing, and has no
// network. A job object limits memory and processes and ends the program with
// Cairn. Where no container can be made, Check says so.
package sandbox

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"time"
)

// LaunchArg is the first argument of the launcher. The program using this
// package must call Launch when it sees it, before anything else.
const LaunchArg = "__cairn-extension-launch"

// Spec is a program to start.
type Spec struct {
	Path        string   // absolute
	Args        []string // without the program name
	Dir         string   // working folder, and the only one it may read besides the system's
	Env         []string
	MemoryBytes int64
	// ReadPaths are more folders or files it may read and run, e.g. an
	// interpreter.
	ReadPaths []string
	// Unconfined starts it even where the platform cannot confine it.
	Unconfined bool
}

// Level says how well a program is held.
type Level string

const (
	Confined   Level = "confined" // files, network and other processes are out of reach
	LimitsOnly Level = "limits"   // memory and processes only
)

// ErrNotConfined: the platform cannot hold the program.
var ErrNotConfined = errors.New("cette machine ne peut pas isoler une extension")

// Usage is what the program consumed.
type Usage struct {
	MemoryBytes int64
	CPU         time.Duration
}

// Process is a started program.
type Process struct {
	Stdin  io.WriteCloser
	Stdout io.ReadCloser
	Stderr io.ReadCloser
	Level  Level

	cmd  *exec.Cmd
	done chan struct{}
	err  error
}

// Done is closed when the program has ended.
func (p *Process) Done() <-chan struct{} { return p.done }

// Err is why it ended; only valid after Done.
func (p *Process) Err() error { return p.err }

func (p *Process) Pid() int { return p.cmd.Process.Pid }

// pipes connects the three standard streams with files Cairn owns, so
// that waiting for the program never waits for its output to be read.
func (p *Process) pipes() (closeChild func(), err error) {
	var files []*os.File
	fail := func(err error) (func(), error) {
		for _, f := range files {
			f.Close()
		}
		return nil, err
	}
	pipe := func() (r, w *os.File, err error) {
		if r, w, err = os.Pipe(); err == nil {
			files = append(files, r, w)
		}
		return
	}
	inR, inW, err := pipe()
	if err != nil {
		return fail(err)
	}
	outR, outW, err := pipe()
	if err != nil {
		return fail(err)
	}
	errR, errW, err := pipe()
	if err != nil {
		return fail(err)
	}
	p.cmd.Stdin, p.cmd.Stdout, p.cmd.Stderr = inR, outW, errW
	p.Stdin, p.Stdout, p.Stderr = inW, outR, errR
	return func() { inR.Close(); outW.Close(); errW.Close() }, nil
}

func (p *Process) closePipes() {
	p.Stdin.Close()
	p.Stdout.Close()
	p.Stderr.Close()
}
