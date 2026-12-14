package cli

import (
	"flag"
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/store"
)

func init() {
	register(command{
		name:    "audit",
		summary: "show the audit log (read-only)",
		setup: func(fs *flag.FlagSet) func(Env) error {
			cfgPath := fs.String("config", "cairn.json", "configuration file")
			asJSON := fs.Bool("json", false, "JSON output")
			target := fs.String("target", "", "only this target, e.g. clientxcms:main:1234")
			since := fs.Duration("since", 0, "only events newer than this, e.g. 24h")
			limit := fs.Int("limit", 50, "maximum number of events")
			return func(env Env) error {
				cfg, err := config.Load(*cfgPath, env.Getenv)
				if err != nil {
					return err
				}
				f := collectFlags{timeout: 30 * time.Second}
				ctx, cancel := f.context()
				defer cancel()
				st, err := openStore(ctx, env, cfg)
				if err != nil {
					return err
				}
				defer st.Close(ctx)
				filter := store.AuditFilter{Target: *target, Limit: *limit}
				if *since > 0 {
					filter.Since = time.Now().Add(-*since)
				}
				events, err := st.ListAudit(ctx, filter)
				if err != nil {
					return err
				}
				if *asJSON {
					return writeJSON(env.Out, events)
				}
				if len(events) == 0 {
					fmt.Fprintln(env.Out, "Journal vide.")
					return nil
				}
				tw := tabwriter.NewWriter(env.Out, 0, 2, 2, ' ', 0)
				fmt.Fprintln(tw, "QUAND\tQUI\tACTION\tCIBLE\tÉTAPE\tOPÉRATION\tDÉTAIL")
				for _, e := range events {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", e.Time.Local().Format("2006-01-02 15:04:05"), e.Actor, e.Action, e.Target, e.Step, e.OpID, dash(e.Detail))
				}
				return tw.Flush()
			}
		},
	})
}
