package cli

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/kenyrb974/cairn/internal/finance"
)

// financeDues prints the bills and the late customers. Payments are
// recorded in the console.
func financeDues(fs *flag.FlagSet) func(Env) error {
	var f financeFlags
	f.bind(fs)
	return func(env Env) error {
		settings, err := finance.LoadSettings(f.settings)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		loc, err := f.loc()
		if err != nil {
			return err
		}
		ctx, cancel := f.context()
		defer cancel()
		l, st, err := f.ledger(ctx, env, "read")
		if err != nil {
			return err
		}
		defer st.Close(ctx)
		bs, ok := st.(finance.BillStore)
		if !ok {
			return errors.New("this store cannot hold the bills")
		}
		entries, err := l.Store.Entries(ctx, finance.EntryFilter{})
		if err != nil {
			return err
		}
		bills, err := bs.Bills(ctx)
		if err != nil {
			return err
		}
		skips, err := bs.Skips(ctx)
		if err != nil {
			return err
		}
		recv, err := bs.Receivables(ctx)
		if err != nil {
			return err
		}
		today := finance.DayIn(time.Now(), loc)
		dues := finance.BuildDues(bills, skips, settings, entries, today)
		debtors := finance.BuildDebtors(recv, dues, entries, today)
		toPay := []finance.Due{}
		for _, d := range dues {
			if d.Kind != finance.Receipt && d.Open() {
				toPay = append(toPay, d)
			}
		}
		if f.json {
			return writeJSON(env.Out, map[string]any{"to_pay": toPay, "debtors": debtors})
		}
		tw := tabwriter.NewWriter(env.Out, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "DATE LIMITE\tÀ QUI\tPOUR QUOI\tRESTE\tJOURS")
		for _, d := range toPay {
			amount := d.Remaining.String()
			if d.Estimated {
				amount += " (estimation)"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\n", d.Date.Format("02/01/2006"), trunc(d.Party, 32), dash(d.Label), amount, d.Days)
		}
		fmt.Fprintln(tw, "\nCLIENT\tEN RETARD\tTOTAL DÛ\tJOURS DE RETARD")
		for _, p := range debtors {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%d\n", trunc(p.Party, 48), p.Late, p.Total, p.DaysLate)
		}
		return tw.Flush()
	}
}
