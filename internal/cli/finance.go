package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
)

func init() {
	register(command{
		name:    "finance",
		summary: "receipts book, URSSAF, CFE and profitability (see cairn finance help)",
		sub: map[string]command{
			"sync":         {name: "sync", summary: "import paid invoices from the billing systems into the receipts book", setup: financeSync},
			"ledger":       {name: "ledger", summary: "print the receipts book or the purchases register (CSV export)", setup: financeLedger},
			"report":       {name: "report", summary: "month by month: turnover, URSSAF, CFE, costs, result, break-even", setup: financeReport},
			"add-receipt":  {name: "add-receipt", summary: "record a receipt that is not in the billing system", setup: financeAdd(finance.Receipt)},
			"add-purchase": {name: "add-purchase", summary: "record a purchase in the purchases register", setup: financeAdd(finance.Purchase)},
			"dues":         {name: "dues", summary: "what you have to pay (URSSAF, CFE, suppliers) and which customers are late", setup: financeDues},
			"cancel":       {name: "cancel", summary: "cancel an entry with a counter-entry (asks for confirmation)", setup: financeCancel},
			"refund":       {name: "refund", summary: "record money given back on a receipt, in part or in full (asks for confirmation)", setup: financeRefund},
			"verify":       {name: "verify", summary: "check that no entry was modified or removed", setup: financeVerify},
		},
	})
}

// financeFlags are shared by finance sub-commands.
type financeFlags struct {
	collectFlags
	settings string
	tz       string
}

func (f *financeFlags) bind(fs *flag.FlagSet) {
	f.collectFlags.bind(fs)
	fs.StringVar(&f.settings, "finance", "finance.json", "finance settings file")
	fs.StringVar(&f.tz, "tz", "Europe/Paris", "business time zone")
}

func (f *financeFlags) loc() (*time.Location, error) {
	loc, err := time.LoadLocation(f.tz)
	if err != nil {
		return nil, fmt.Errorf("time zone %q: %w", f.tz, err)
	}
	return loc, nil
}

// load returns the finance settings of the console, or of the file.
func (f *financeFlags) load(env Env) (*finance.Settings, error) {
	s, err := f.open(env)
	if err != nil {
		return nil, err
	}
	ctx, cancel := f.context()
	defer cancel()
	defer s.withConsole(ctx, env, settingsFiles{finance: f.settings})()
	if s.settings != nil {
		set, err := s.settings.Finance()
		if err != nil {
			return nil, err
		}
		return s.settings.State().WithMachineCosts(set), nil
	}
	return finance.LoadSettings(f.settings)
}

// ledger opens the store and returns it as a finance ledger store.
func (f *financeFlags) ledger(ctx context.Context, env Env, actor string) (*finance.Ledger, store.Store, error) {
	s, err := f.open(env)
	if err != nil {
		return nil, nil, err
	}
	st, err := openStore(ctx, env, s.cfg)
	if err != nil {
		return nil, nil, err
	}
	ls, ok := st.(finance.LedgerStore)
	if !ok {
		st.Close(ctx)
		return nil, nil, errors.New("this store cannot hold the ledger")
	}
	return &finance.Ledger{Store: ls, Now: time.Now, Actor: actor}, st, nil
}

func actorOf(env Env, flagValue string) (string, error) {
	who := flagValue
	if who == "" {
		who = firstNonEmpty(env.Getenv("USER"), env.Getenv("USERNAME"))
	}
	if who == "" {
		return "", errors.New("cannot tell who you are: pass -actor")
	}
	return who, nil
}

func parseDay(s string, loc *time.Location) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	t, err := time.ParseInLocation("2006-01-02", s, time.UTC)
	if err != nil {
		return time.Time{}, fmt.Errorf("date %q: want YYYY-MM-DD", s)
	}
	return t, nil
}

func parseMonth(s string) (time.Time, error) {
	t, err := time.Parse("2006-01", s)
	if err != nil {
		return time.Time{}, fmt.Errorf("month %q: want YYYY-MM", s)
	}
	return t, nil
}

// --- sync ------------------------------------------------------------------

func financeSync(fs *flag.FlagSet) func(Env) error {
	var f financeFlags
	f.bind(fs)
	since := fs.String("since", "", "only invoices paid on or after this day (YYYY-MM-DD); default: all, already recorded ones are skipped")
	actor := fs.String("actor", "", "who runs the import (default: system user)")
	return func(env Env) error {
		who, err := actorOf(env, *actor)
		if err != nil {
			return err
		}
		settings, err := f.load(env)
		if err != nil {
			return err
		}
		loc, err := f.loc()
		if err != nil {
			return err
		}
		from, err := parseDay(*since, loc)
		if err != nil {
			return err
		}
		s, err := f.open(env)
		if err != nil {
			return err
		}
		ctx, cancel := f.context()
		defer cancel()
		l, st, err := f.ledger(ctx, env, who)
		if err != nil {
			return err
		}
		defer st.Close(ctx)
		if err := s.attach(ctx, st, env, settingsFiles{}); err != nil {
			return err
		}
		sources := liveOperator{s}.PaymentSources()
		if len(sources) == 0 {
			return errors.New("no billing source (clientxcms, whmcs) in the configuration")
		}
		release, err := myTurn(ctx, env, st)
		if err != nil {
			return err
		}
		defer release()
		ctx, cancelWork := f.context() // the wait does not count
		defer cancelWork()
		inv := s.collect(ctx) // to place payments on nodes and offers
		printErrors(env.Out, inv)
		failed := false
		for _, r := range finance.Sync(ctx, l, sources, inv, settings, from, loc) {
			fmt.Fprintf(env.Out, "%s : %d ajoutées, %d déjà inscrites, %d à 0 € ignorées, %d sans nœud identifié\n", r.Source, r.Added, r.Skipped, r.Zero, r.Unplaced)
			if r.Foreign > 0 {
				fmt.Fprintf(env.Out, "%s : %d dans une autre monnaie que l'euro, non inscrites : ajoute-les en euros à la main\n", r.Source, r.Foreign)
			}
			if r.Credit > 0 {
				fmt.Fprintf(env.Out, "%s : %d payées avec le solde du client, non inscrites : l'argent est entré avec le dépôt\n", r.Source, r.Credit)
			}
			if r.Err != nil {
				fmt.Fprintf(env.Out, "  erreur : %v\n", r.Err)
				failed = true
			}
		}
		if bs, ok := st.(finance.BillStore); ok {
			for src, err := range finance.SyncUnpaid(ctx, bs, sources, time.Now(), loc) {
				fmt.Fprintf(env.Out, "%s : impayés non lus : %v\n", src, err)
				failed = true
			}
		}
		if failed {
			return &ExitError{Code: 1}
		}
		return nil
	}
}

// --- ledger ----------------------------------------------------------------

func financeLedger(fs *flag.FlagSet) func(Env) error {
	var f financeFlags
	f.bind(fs)
	kind := fs.String("kind", "receipt", "receipt (livre des recettes), purchase (registre des achats) or levy (cotisations et impôts)")
	from := fs.String("from", "", "first day YYYY-MM-DD")
	to := fs.String("to", "", "last day YYYY-MM-DD")
	asCSV := fs.Bool("csv", false, "CSV output (semicolon, French decimals) for archiving or a spreadsheet")
	return func(env Env) error {
		if k := finance.Kind(*kind); k != finance.Receipt && k != finance.Purchase && k != finance.Levy {
			return fmt.Errorf("-kind must be receipt, purchase or levy")
		}
		fromT, err := parseDay(*from, nil)
		if err != nil {
			return err
		}
		toT, err := parseDay(*to, nil)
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
		entries, err := l.Store.Entries(ctx, finance.EntryFilter{Kind: finance.Kind(*kind), From: fromT, To: toT})
		if err != nil {
			return err
		}
		finance.SortBook(entries)
		switch {
		case *asCSV:
			return finance.WriteLedgerCSV(env.Out, entries)
		case f.json:
			return writeJSON(env.Out, entries)
		}
		printLedger(env.Out, entries, finance.Kind(*kind))
		return nil
	}
}

func printLedger(w io.Writer, entries []finance.Entry, kind finance.Kind) {
	title := map[finance.Kind]string{finance.Receipt: "Livre des recettes", finance.Purchase: "Registre des achats", finance.Levy: "Cotisations et impôts"}[kind]
	party := map[finance.Kind]string{finance.Receipt: "CLIENT", finance.Purchase: "FOURNISSEUR", finance.Levy: "ORGANISME"}[kind]
	fmt.Fprintln(w, title)
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintf(tw, "N°\tDATE\t%s\tMODE\tPIÈCE\tMONTANT\tSOURCE\tNŒUD\t\n", party)
	var month, quarter, total finance.Cents
	cur, curQ := "", ""
	flush := func(next string, nextQ string) {
		if cur != "" && next != cur {
			fmt.Fprintf(tw, "\t\t\t\tTotal %s\t%s\t\t\t\n", cur, month)
			month = 0
		}
		if curQ != "" && nextQ != curQ {
			fmt.Fprintf(tw, "\t\t\t\tTotal %s\t%s\t\t\t\n", curQ, quarter)
			quarter = 0
		}
	}
	for _, e := range entries {
		m := e.Date.Format("2006-01")
		q := fmt.Sprintf("%d T%d", e.Date.Year(), (int(e.Date.Month())+2)/3)
		flush(m, q)
		cur, curQ = m, q
		note := ""
		if e.Cancels != 0 {
			note = fmt.Sprintf(" (annule n°%d)", e.Cancels)
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s%s\t%s\t%s\t%s\t\n", e.Seq, e.Date.Format("02/01/2006"), trunc(e.Party, 32), e.Method, e.Reference, note, e.Amount, dash(e.Source), dash(e.Node))
		month += e.Amount
		quarter += e.Amount
		total += e.Amount
	}
	flush("", "")
	fmt.Fprintf(tw, "\t\t\t\tTOTAL\t%s\t\t\t\n", total)
	tw.Flush()
}

func trunc(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// --- report ----------------------------------------------------------------

func financeReport(fs *flag.FlagSet) func(Env) error {
	var f financeFlags
	f.bind(fs)
	year := fs.Int("year", 0, "calendar year (default: current year)")
	from := fs.String("from", "", "first month YYYY-MM (instead of -year)")
	to := fs.String("to", "", "last month YYYY-MM")
	source := fs.String("source", "", "only this billing source, e.g. clientxcms:main")
	node := fs.String("node", "", "only this node (name in finance.json): its revenue and its costs")
	offer := fs.String("offer", "", "only this offer (name in finance.json)")
	category := fs.String("category", "", "only this purchase / recurring category")
	asCSV := fs.Bool("csv", false, "CSV output")
	return func(env Env) error {
		settings, err := f.load(env)
		if err != nil {
			return err
		}
		filter := finance.Filter{Source: *source, Node: *node, Offer: *offer, Category: *category}
		switch {
		case *from != "":
			if filter.From, err = parseMonth(*from); err != nil {
				return err
			}
			filter.To = filter.From.AddDate(0, 11, 0)
			if *to != "" {
				if filter.To, err = parseMonth(*to); err != nil {
					return err
				}
			}
		default:
			y := *year
			if y == 0 {
				y = time.Now().Year()
			}
			filter.From = time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC)
			filter.To = time.Date(y, 12, 1, 0, 0, 0, 0, time.UTC)
		}
		if err := checkFilterNames(settings, filter); err != nil {
			return err
		}
		ctx, cancel := f.context()
		defer cancel()
		l, st, err := f.ledger(ctx, env, "read")
		if err != nil {
			return err
		}
		defer st.Close(ctx)
		entries, err := l.Store.Entries(ctx, finance.EntryFilter{})
		if err != nil {
			return err
		}
		rep := finance.BuildReport(entries, settings, filter)
		switch {
		case f.json:
			return writeJSON(env.Out, rep)
		case *asCSV:
			return finance.WriteReportCSV(env.Out, rep)
		}
		printReport(env.Out, rep, settings, filter, entries)
		return nil
	}
}

func checkFilterNames(s *finance.Settings, f finance.Filter) error {
	if f.Node != "" {
		ok := false
		for _, n := range s.Nodes {
			ok = ok || n.Name == f.Node
		}
		if !ok {
			return fmt.Errorf("unknown node %q in finance settings", f.Node)
		}
	}
	if f.Offer != "" {
		ok := false
		for _, o := range s.Offers {
			ok = ok || o.Name == f.Offer
		}
		if !ok {
			return fmt.Errorf("unknown offer %q in finance settings", f.Offer)
		}
	}
	return nil
}

var monthsFR = []string{"", "janv.", "févr.", "mars", "avr.", "mai", "juin", "juil.", "août", "sept.", "oct.", "nov.", "déc."}

func printReport(w io.Writer, rep finance.Report, s *finance.Settings, f finance.Filter, entries []finance.Entry) {
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "MOIS\tCA\tURSSAF\tCFE\tNŒUDS\tRÉCURRENT\tACHATS\tFRAIS VAR.\tRÉSULTAT\tCUMUL\tSEUIL\tÉCART\t")
	row := func(label string, r finance.MonthRow) {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t\n", label, r.Turnover, r.Contributions, r.CFE, r.NodeCosts, r.Recurring, r.Purchases, r.Variable, r.Result, r.Cumulative, r.BreakEven, r.BreakEvenGap)
	}
	for _, r := range rep.Rows {
		row(fmt.Sprintf("%s %d", monthsFR[r.Month.Month()], r.Month.Year()), r)
	}
	row("TOTAL", rep.Total)
	tw.Flush()

	n := len(rep.Rows)
	if n > 0 {
		avgBE := finance.Cents(int64(rep.Total.BreakEven) / int64(n))
		fmt.Fprintf(w, "\nSeuil de rentabilité moyen : %s de CA par mois", avgBE)
		if rep.AvgTicket > 0 {
			fmt.Fprintf(w, ", soit environ %d paiements au ticket moyen de %s", (int64(avgBE)+int64(rep.AvgTicket)-1)/int64(rep.AvgTicket), rep.AvgTicket)
		}
		fmt.Fprintln(w, ".")
		rate := strings.Replace(strconv.FormatFloat(rep.Rows[n-1].Rate, 'f', 1, 64), ".", ",", 1)
		fmt.Fprintf(w, "Taux de cotisations appliqué : %s %% (%s", rate, s.Activity)
		if s.VersementLiberatoire {
			fmt.Fprint(w, ", avec versement libératoire")
		}
		fmt.Fprintln(w, ").")
	}
	if f.Node == "" && f.Offer == "" && f.Source == "" && n > 0 {
		yearly := finance.YearlyTurnover(entries)
		for y := rep.Rows[0].Month.Year(); y <= rep.Rows[n-1].Month.Year(); y++ {
			a, note := finance.CFEAnnual(s, y, yearly)
			fmt.Fprintf(w, "CFE %d estimée : %s (%s).\n", y, a, note)
		}
	}
	for _, a := range rep.Alerts {
		fmt.Fprintln(w, "⚠", a)
	}
	for _, note := range rep.Notes {
		fmt.Fprintln(w, "Note :", note)
	}
	fmt.Fprintln(w, "Estimations : elles ne remplacent ni la déclaration URSSAF ni l'avis de CFE.")
}

// --- manual entries --------------------------------------------------------

func financeAdd(kind finance.Kind) func(fs *flag.FlagSet) func(Env) error {
	return func(fs *flag.FlagSet) func(Env) error {
		var f financeFlags
		f.bind(fs)
		date := fs.String("date", "", "payment day YYYY-MM-DD (required)")
		amount := fs.String("amount", "", "amount in euros, e.g. 12,50 (required)")
		partyName := map[finance.Kind]string{finance.Receipt: "client", finance.Purchase: "supplier"}[kind]
		party := fs.String(partyName, "", partyName+" (required)")
		method := fs.String("method", "", "payment method: card, transfer, paypal, cash, cheque... (required)")
		ref := fs.String("ref", "", "supporting document reference, e.g. invoice number (required)")
		node := fs.String("node", "", "node name in finance.json, if the entry belongs to one")
		category := fs.String("category", "", "category (purchases), e.g. matériel, licence, domaine")
		note := fs.String("note", "", "free note")
		actor := fs.String("actor", "", "who records it (default: system user)")
		return func(env Env) error {
			who, err := actorOf(env, *actor)
			if err != nil {
				return err
			}
			d, err := parseDay(*date, nil)
			if err != nil || d.IsZero() {
				return errors.New("-date YYYY-MM-DD is required")
			}
			amt, err := finance.ParseEUR(*amount)
			if err != nil {
				return fmt.Errorf("-amount: %w", err)
			}
			if *node != "" {
				settings, err := f.load(env)
				if err != nil {
					return err
				}
				if err := checkFilterNames(settings, finance.Filter{Node: *node}); err != nil {
					return err
				}
			}
			ctx, cancel := f.context()
			defer cancel()
			l, st, err := f.ledger(ctx, env, who)
			if err != nil {
				return err
			}
			defer st.Close(ctx)
			e, err := l.Append(ctx, finance.Entry{
				Kind: kind, Date: finance.Date{Time: d}, Amount: amt, Party: *party, Method: *method, Reference: *ref,
				Source: "manual", Node: *node, Category: *category, Note: *note,
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(env.Out, "Écriture n°%d inscrite : %s, %s, %s.\n", e.Seq, e.Date.Format("02/01/2006"), e.Party, e.Amount)
			return nil
		}
	}
}

func financeRefund(fs *flag.FlagSet) func(Env) error {
	var f financeFlags
	f.bind(fs)
	seq := fs.Int64("seq", 0, "receipt given back (required)")
	amount := fs.String("amount", "", "euros given back, e.g. 1,50 (required)")
	date := fs.String("date", "", "day the money went back, YYYY-MM-DD (required)")
	reason := fs.String("reason", "", "why (required, written in the book)")
	method := fs.String("method", "", "card, transfer, paypal... (default: like the payment)")
	actor := fs.String("actor", "", "who records it (default: system user)")
	return func(env Env) error {
		who, err := actorOf(env, *actor)
		if err != nil {
			return err
		}
		if *seq <= 0 || strings.TrimSpace(*reason) == "" {
			return errors.New("-seq and -reason are required")
		}
		cents, err := finance.ParseEUR(*amount)
		if err != nil || cents <= 0 {
			return errors.New("-amount must be a positive amount, e.g. 1,50")
		}
		d, err := time.Parse("2006-01-02", *date)
		if err != nil || d.After(time.Now()) {
			return errors.New("-date must be a past day, YYYY-MM-DD")
		}
		fmt.Fprintf(env.Out, "Un remboursement de %s va être inscrit sur le n°%d. Cairn n'envoie pas d'argent. Retape ce numéro pour confirmer : ", cents, *seq)
		line, _ := bufio.NewReader(env.In).ReadString('\n')
		if strings.TrimSpace(line) != strconv.FormatInt(*seq, 10) {
			return errors.New("aborted: confirmation did not match")
		}
		ctx, cancel := f.context()
		defer cancel()
		l, st, err := f.ledger(ctx, env, who)
		if err != nil {
			return err
		}
		defer st.Close(ctx)
		all, err := finance.StoredEntries(ctx, l.Store)
		if err != nil {
			return err
		}
		e, err := l.Refund(ctx, *seq, finance.Refund{Amount: cents, Date: finance.Date{Time: d}, Note: strings.TrimSpace(*reason), Method: *method,
			Known: finance.RefundsBySeq(all)[*seq].Count})
		if err != nil {
			return err
		}
		fmt.Fprintf(env.Out, "Écriture n°%d inscrite : rembourse le n°%d (%s).\n", e.Seq, *seq, e.Amount)
		return nil
	}
}

func financeCancel(fs *flag.FlagSet) func(Env) error {
	var f financeFlags
	f.bind(fs)
	seq := fs.Int64("seq", 0, "entry number to cancel (required)")
	reason := fs.String("reason", "", "why (required, written in the book)")
	actor := fs.String("actor", "", "who cancels (default: system user)")
	return func(env Env) error {
		who, err := actorOf(env, *actor)
		if err != nil {
			return err
		}
		if *seq <= 0 || strings.TrimSpace(*reason) == "" {
			return errors.New("-seq and -reason are required")
		}
		fmt.Fprintf(env.Out, "Une écriture d'annulation va être ajoutée pour le n°%d. Retape ce numéro pour confirmer : ", *seq)
		line, _ := bufio.NewReader(env.In).ReadString('\n')
		if strings.TrimSpace(line) != strconv.FormatInt(*seq, 10) {
			return errors.New("aborted: confirmation did not match")
		}
		ctx, cancel := f.context()
		defer cancel()
		l, st, err := f.ledger(ctx, env, who)
		if err != nil {
			return err
		}
		defer st.Close(ctx)
		e, err := l.Cancel(ctx, *seq, *reason)
		if err != nil {
			return err
		}
		fmt.Fprintf(env.Out, "Écriture n°%d inscrite : annule le n°%d (%s).\n", e.Seq, *seq, e.Amount)
		return nil
	}
}

func financeVerify(fs *flag.FlagSet) func(Env) error {
	var f financeFlags
	f.bind(fs)
	return func(env Env) error {
		ctx, cancel := f.context()
		defer cancel()
		l, st, err := f.ledger(ctx, env, "read")
		if err != nil {
			return err
		}
		defer st.Close(ctx)
		all, err := finance.StoredEntries(ctx, l.Store)
		if err != nil {
			return err
		}
		if err := finance.Verify(all); err != nil {
			fmt.Fprintln(env.Out, "ALERTE :", err)
			return &ExitError{Code: 2}
		}
		fmt.Fprintf(env.Out, "Chaîne intacte : %d écritures vérifiées.\n", len(all))
		return nil
	}
}
