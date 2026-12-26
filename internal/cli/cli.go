// Package cli implements the cairn command line: a small registry of
// sub-commands on top of the standard flag package.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/store"
)

// Version is set at build time with -ldflags "-X .../internal/cli.Version=v0.1.0".
var Version = "dev"

// Env carries what a command needs from the outside world, so commands can
// be tested without touching the real process.
type Env struct {
	In     io.Reader
	Out    io.Writer
	Err    io.Writer
	Getenv func(string) string
	// Args are the arguments that are not flags, for the commands that
	// declare some.
	Args []string
	// OpenStore overrides the store backend (tests). Nil means MongoDB.
	OpenStore func(context.Context, *config.Config) (store.Store, error)
}

type command struct {
	name    string
	summary string
	// args describes the arguments after the name, "" for none, e.g. "<id>".
	args string
	// setup declares flags and returns the function that runs the command.
	setup func(fs *flag.FlagSet) func(env Env) error
	// sub holds sub-commands (e.g. "finance report"); setup is then unused.
	sub map[string]command
}

var commands = map[string]command{}

func register(c command) { commands[c.name] = c }

// ExitError ends the process with a specific code and no message.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("exit status %d", e.Code) }

// Main runs the CLI and returns the process exit code.
func Main(args []string, in io.Reader, out, errOut io.Writer, getenv func(string) string) int {
	env := Env{In: in, Out: out, Err: errOut, Getenv: getenv}
	if err := Run(args, env); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		var ee *ExitError
		if errors.As(err, &ee) {
			return ee.Code
		}
		fmt.Fprintln(errOut, "cairn:", err)
		return 1
	}
	return 0
}

// Run dispatches to a sub-command.
func Run(args []string, env Env) error {
	if len(args) == 0 {
		printUsage(env.Out)
		return nil
	}
	switch args[0] {
	case "-h", "--help", "help":
		printUsage(env.Out)
		return nil
	case "-v", "--version", "version":
		fmt.Fprintln(env.Out, "cairn", Version)
		return nil
	}
	c, ok := commands[args[0]]
	if !ok {
		printUsage(env.Err)
		return fmt.Errorf("unknown command %q", args[0])
	}
	name := c.name
	if c.sub != nil {
		if len(args) < 2 || args[1] == "-h" || args[1] == "help" {
			printSubUsage(env.Out, c)
			return nil
		}
		sc, ok := c.sub[args[1]]
		if !ok {
			printSubUsage(env.Err, c)
			return fmt.Errorf("unknown command %q %q", c.name, args[1])
		}
		c, args, name = sc, args[1:], c.name+" "+sc.name
	}
	fs := flag.NewFlagSet("cairn "+name, flag.ContinueOnError)
	fs.SetOutput(env.Err)
	run := c.setup(fs)
	if c.args != "" {
		fs.Usage = func() {
			fmt.Fprintf(fs.Output(), "Usage: cairn %s %s [flags]\n", name, c.args)
			fs.PrintDefaults()
		}
	}
	for args = args[1:]; ; {
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		if c.args == "" {
			return fmt.Errorf("%s: unexpected argument %q", name, fs.Arg(0))
		}
		if i := len(args) - fs.NArg() - 1; i >= 0 && args[i] == "--" { // only arguments from there
			env.Args = append(env.Args, fs.Args()...)
			break
		}
		env.Args = append(env.Args, fs.Arg(0)) // flags may follow
		args = fs.Args()[1:]
	}
	return run(env)
}

func printUsage(w io.Writer) {
	names := make([]string, 0, len(commands))
	for n := range commands {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("Usage: cairn <command> [flags]\n\nCommands:\n")
	for _, n := range names {
		fmt.Fprintf(&b, "  %-11s %s\n", n, commands[n].summary)
	}
	b.WriteString("  version     print the version\n\nRun 'cairn <command> -h' for the flags of a command.\n")
	io.WriteString(w, b.String())
}

func printSubUsage(w io.Writer, c command) {
	names := make([]string, 0, len(c.sub))
	for n := range c.sub {
		names = append(names, n)
	}
	sort.Strings(names)
	fmt.Fprintf(w, "Usage: cairn %s <command> [flags]\n\nCommands:\n", c.name)
	for _, n := range names {
		fmt.Fprintf(w, "  %-13s %s\n", strings.TrimSpace(n+" "+c.sub[n].args), c.sub[n].summary)
	}
}
