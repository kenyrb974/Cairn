// Command cairn is the operator CLI. All logic lives in internal/cli.
package main

import (
	"os"
	_ "time/tzdata" // Europe/Paris on machines without a zone database (Windows)

	"github.com/kenyrb974/cairn/internal/cli"
	"github.com/kenyrb974/cairn/internal/extension/sandbox"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == sandbox.LaunchArg { // Cairn starting an extension
		sandbox.Launch(os.Args[2:])
	}
	os.Exit(cli.Main(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}
