package cli

import (
	"flag"
	"fmt"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

func init() {
	register(command{
		name:    "inventory",
		summary: "collect every source and print the inventory (read-only)",
		setup: func(fs *flag.FlagSet) func(Env) error {
			var f collectFlags
			f.bind(fs)
			save := fs.Bool("save", false, "save the inventory in the store (MongoDB)")
			return func(env Env) error {
				s, err := f.open(env)
				if err != nil {
					return err
				}
				ctx, cancel := f.context()
				defer cancel()
				var st store.Store
				if *save {
					if st, err = openStore(ctx, env, s.cfg); err != nil {
						return err
					}
					defer st.Close(ctx)
					if err := s.attach(ctx, st, env, settingsFiles{}); err != nil {
						return err
					}
				}
				if !*save {
					defer s.withConsole(ctx, env, settingsFiles{})()
				}
				inv := s.collect(ctx)
				if *save {
					if err := st.SaveInventory(ctx, inv); err != nil {
						return fmt.Errorf("save inventory: %w", err)
					}
					fmt.Fprintln(env.Err, "Inventaire enregistré.")
				}
				if f.json {
					return writeJSON(env.Out, inv)
				}
				printStats(env.Out, core.ComputeStats(inv))
				fmt.Fprintln(env.Out)
				printInventory(env.Out, inv)
				printErrors(env.Out, inv)
				return nil
			}
		},
	})
}
