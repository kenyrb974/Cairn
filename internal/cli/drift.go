package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/kenyrb974/cairn/internal/drift"
)

func init() {
	register(command{
		name:    "drift",
		summary: "report differences between billing and panels (read-only)",
		setup: func(fs *flag.FlagSet) func(Env) error {
			var f collectFlags
			f.bind(fs)
			rules := fs.Bool("rules", false, "list the rules and exit")
			sendAlerts := fs.Bool("alert", false, "send the high severity findings and the sources in error to the alert channels of cairn.json")
			return func(env Env) error {
				if *rules {
					printRules(env.Out)
					return nil
				}
				s, err := f.open(env)
				if err != nil {
					return err
				}
				ctx, cancel := f.context()
				defer cancel()
				defer s.withConsole(ctx, env, settingsFiles{})()
				inv := s.collect(ctx)
				if *sendAlerts {
					m := s.monitor(stderrLog(env))
					if m == nil {
						return errors.New(`-alert: no alert channel in cairn.json or in the console`)
					}
					m.Inventory(ctx, inv) // a fresh monitor: everything is reported
				}
				r := drift.Analyze(inv)
				if f.json {
					if err := writeJSON(env.Out, r); err != nil {
						return err
					}
				} else {
					printDrift(env.Out, r)
					printErrors(env.Out, inv)
				}
				if r.HasHigh() {
					// Exit code 2 lets a scheduled job alert on high findings.
					return &ExitError{Code: 2}
				}
				return nil
			}
		},
	})
}

func printRules(w io.Writer) {
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "CODE\tGRAVITÉ\tRÈGLE")
	for _, r := range drift.Rules {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", r.Code, r.Severity, r.Text)
	}
	tw.Flush()
}

func printDrift(w io.Writer, r *drift.Report) {
	if len(r.Findings) == 0 {
		fmt.Fprintln(w, "Aucun écart détecté.")
	} else {
		tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "CODE\tGRAVITÉ\tLIEN\tDÉTAIL")
		for _, f := range r.Findings {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", f.Code, f.Severity, dash(f.Link), f.Message)
		}
		tw.Flush()
	}
	fmt.Fprintf(w, "\nÉcarts : haute %d, moyenne %d, basse %d, info %d\n",
		r.Counts[drift.High], r.Counts[drift.Medium], r.Counts[drift.Low], r.Counts[drift.Info])
	if len(r.NotEvaluated) > 0 {
		fmt.Fprintln(w, "\nRègles non évaluées :")
		for _, s := range r.NotEvaluated {
			fmt.Fprintf(w, "  %s : %s\n", s.Code, s.Reason)
		}
	}
}
