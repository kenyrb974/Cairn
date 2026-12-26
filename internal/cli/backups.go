package cli

import (
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

func init() {
	register(command{
		name:    "backups",
		summary: "list backups from every backup source, and what has none (read-only)",
		setup: func(fs *flag.FlagSet) func(Env) error {
			var f collectFlags
			f.bind(fs)
			source := fs.String("source", "", "only this backup source")
			limit := fs.Int("n", 50, "backups to print, newest first (0 = all)")
			coverage := fs.Bool("coverage", false, "print the newest backup of each VM and server instead")
			return func(env Env) error {
				inv, err := f.collect(env)
				if err != nil {
					return err
				}
				if *source != "" {
					kept := inv.Backups[:0]
					for _, b := range inv.Backups {
						if b.Ref.Instance == *source {
							kept = append(kept, b)
						}
					}
					inv.Backups = kept
				}
				sort.SliceStable(inv.Backups, func(i, j int) bool { return inv.Backups[i].CreatedAt.After(inv.Backups[j].CreatedAt) })
				if *coverage {
					cov := core.Coverage(inv)
					if f.json {
						printErrors(env.Err, inv) // the list alone would look complete
						return writeJSON(env.Out, cov)
					}
					printCoverage(env.Out, cov, inv.CollectedAt)
				} else {
					list := inv.Backups
					if *limit > 0 && len(list) > *limit {
						list = list[:*limit]
					}
					if f.json {
						printErrors(env.Err, inv)
						return writeJSON(env.Out, list)
					}
					printBackups(env.Out, list, len(inv.Backups))
				}
				printErrors(env.Out, inv)
				return nil
			}
		},
	})
}

func printBackups(w io.Writer, list []core.Backup, total int) {
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "DATE (UTC)\tSOURCE\tEMPLACEMENT\tNOM\tTAILLE\tÉTAT\tCIBLE")
	for _, b := range list {
		target := "-"
		if b.Target != nil {
			target = b.Target.String()
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", b.CreatedAt.Format("2006-01-02 15:04"), b.Ref.Instance,
			dash(b.Location), b.Name, humanBytes(b.Size), backupState(b), target)
	}
	tw.Flush()
	if total > len(list) {
		fmt.Fprintf(w, "\n%d sauvegardes au total, %d affichées (-n 0 pour tout voir).\n", total, len(list))
	}
}

func printCoverage(w io.Writer, cov []core.BackupCoverage, now time.Time) {
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "CIBLE\tTYPE\tNOM\tSAUVEGARDES\tDERNIÈRE BONNE\tÂGE\tÉTAT")
	for _, c := range cov {
		last, ageS, state := "-", "-", "non suivie"
		if c.LastOK != nil {
			last = c.LastOK.CreatedAt.Format("2006-01-02 15:04")
			ageS = now.Sub(c.LastOK.CreatedAt).Round(time.Hour).String()
		}
		switch {
		case !c.Covered:
		case c.Stale(now):
			state = "EN RETARD"
		case c.Last != nil && c.Last.Failed():
			state = "DERNIÈRE EN ÉCHEC"
		default:
			state = "ok"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\t%s\n", c.Target, c.Kind, c.Name, c.Count, last, ageS, state)
	}
	tw.Flush()
}

func backupState(b core.Backup) string {
	switch {
	case b.Verified == "failed":
		return "vérification en échec"
	case b.Status == core.BackupFailed:
		return "échec"
	case b.Status == core.BackupRunning:
		return "en cours"
	case b.Verified == "ok":
		return "ok, vérifiée"
	}
	return "ok"
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d o", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 4; m /= unit {
		div *= unit
		exp++
	}
	return strings.Replace(fmt.Sprintf("%.1f %co", float64(n)/float64(div), "KMGTP"[exp]), ".", ",", 1)
}
