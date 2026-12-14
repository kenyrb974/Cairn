package cli

import (
	"flag"

	"github.com/kenyrb974/cairn/internal/core"
)

func init() {
	register(command{
		name:    "stats",
		summary: "print counters per source (read-only)",
		setup: func(fs *flag.FlagSet) func(Env) error {
			var f collectFlags
			f.bind(fs)
			return func(env Env) error {
				inv, err := f.collect(env)
				if err != nil {
					return err
				}
				st := core.ComputeStats(inv)
				if f.json {
					return writeJSON(env.Out, st)
				}
				printStats(env.Out, st)
				printErrors(env.Out, inv)
				return nil
			}
		},
	})
}
