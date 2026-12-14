// Command cairn is the operator CLI. All logic lives in internal/cli.
package main

import (
	"os"
	_ "time/tzdata" // Europe/Paris on machines without a zone database (Windows)

	"github.com/kenyrb974/cairn/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}
