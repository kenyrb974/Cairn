// Package monthly makes the file of a month: what came in, what went out, who
// left, and whether the promises were kept, with the registers next to it for
// the accountant. It only reads what Cairn already keeps, so the file of a
// past month can be made again at any time.
package monthly

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/growth"
	"github.com/kenyrb974/cairn/internal/sla"
	"github.com/kenyrb974/cairn/internal/status"
)

// Part is something the file may hold: a section of the report, or a table
// for a spreadsheet.
type Part struct{ Key, Label, Desc string }

// Sections of the report, in their order.
var Sections = []Part{
	{"result", "Résultat", "Ce qui est entré, ce qui est sorti et ce qu'il reste, comparé au mois d'avant et à l'année d'avant."},
	{"offers", "Recettes par offre", "Ce que chaque offre a fait entrer."},
	{"machines", "Résultat par machine", "Ce que chaque machine a rapporté et coûté."},
	{"purchases", "Achats par catégorie", "Les achats inscrits ce mois-ci."},
	{"customers", "Clients et services", "Combien sont là, arrivés et partis."},
	{"debtors", "Impayés", "Qui doit encore payer, le jour où le dossier est fait."},
	{"sla", "Disponibilité promise", "Chaque engagement, comparé à ce qui a été mesuré."},
	{"incidents", "Incidents", "Les pannes déclarées ce mois-ci."},
}

// Files are the tables, one CSV each.
var Files = []Part{
	{"receipts", "recettes.csv", "Les recettes du mois, dans l'ordre du livre."},
	{"purchases", "achats.csv", "Les achats du mois."},
	{"levies", "cotisations.csv", "Les cotisations et impôts payés dans le mois."},
	{"year", "rentabilite.csv", "La rentabilité des douze derniers mois."},
	{"debtors", "impayes.csv", "Les factures encore à payer, le jour où le dossier est fait."},
}

// Choice is what the file holds.
type Choice struct {
	Sections []string `json:"sections"`
	Files    []string `json:"files"`
}

func keys(parts []Part) []string {
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = p.Key
	}
	return out
}

// Everything is the choice until a person makes one.
func Everything() Choice { return Choice{Sections: keys(Sections), Files: keys(Files)} }

var (
	ErrPart    = errors.New("une partie du dossier est inconnue")
	ErrNothing = errors.New("choisis au moins une partie ou un tableau")
)

// Validate also puts the parts back in their order.
func (c *Choice) Validate() error {
	if len(c.Sections)+len(c.Files) == 0 {
		return ErrNothing
	}
	for _, x := range []struct {
		list *[]string
		all  []Part
	}{{&c.Sections, Sections}, {&c.Files, Files}} {
		out := []string{}
		for _, p := range x.all {
			if slices.Contains(*x.list, p.Key) {
				out = append(out, p.Key)
			}
		}
		for _, k := range *x.list {
			if !slices.Contains(out, k) {
				return ErrPart
			}
		}
		*x.list = out
	}
	return nil
}

// Section is one table of the report. Cells are ready to be shown.
type Section struct {
	Key, Title string
	Note       string
	Head       []string // the first column names, the others are figures
	Rows       [][]string
	Named      bool // the first column holds names given by people
}

// Source is where a month is read from.
type Source struct {
	Store    any // what it can keep decides what the report can say
	Settings *finance.Settings
	Inv      *core.Inventory
	Loc      *time.Location
	Now      time.Time
}

// Month is what Cairn knows of one month.
type Month struct {
	First   time.Time // first day, UTC as in the ledger
	Made    time.Time
	Running bool // not over yet

	src     Source
	entries []finance.Entry // the whole ledger
	debtors []finance.Debtor
	growth  *growth.Month
	sla     [][]string
	notices []status.Notice
}

// ErrMonth: not a month, or one that has not begun.
var ErrMonth = errors.New("mois inconnu : écris par exemple 2026-11")

// Parse reads 2026-11. An empty text is the last month that is over.
func Parse(v string, now time.Time, loc *time.Location) (time.Time, error) {
	n := now.In(loc)
	current := time.Date(n.Year(), n.Month(), 1, 0, 0, 0, 0, time.UTC)
	if v == "" {
		return current.AddDate(0, -1, 0), nil
	}
	t, err := time.Parse("2006-01", v)
	if err != nil || t.After(current) || t.Year() < 2000 {
		return t, ErrMonth
	}
	return t, nil
}

// Load reads the month from the store.
func Load(ctx context.Context, src Source, first time.Time) (*Month, error) {
	ls, ok := src.Store.(finance.LedgerStore)
	if !ok || src.Settings == nil {
		return nil, errors.New("les finances ne sont pas encore réglées")
	}
	from, to := sla.Month(time.Date(first.Year(), first.Month(), 1, 12, 0, 0, 0, src.Loc), src.Loc)
	m := &Month{First: first, Made: src.Now, Running: src.Now.Before(to), src: src}
	var err error
	if m.entries, err = ls.Entries(ctx, finance.EntryFilter{}); err != nil {
		return nil, fmt.Errorf("ledger: %w", err)
	}
	if bs, ok := src.Store.(finance.BillStore); ok {
		bills, err := bs.Bills(ctx)
		if err != nil {
			return nil, fmt.Errorf("bills: %w", err)
		}
		skips, err := bs.Skips(ctx)
		if err != nil {
			return nil, fmt.Errorf("bills: %w", err)
		}
		recv, err := bs.Receivables(ctx)
		if err != nil {
			return nil, fmt.Errorf("receivables: %w", err)
		}
		today := finance.DayIn(src.Now, src.Loc)
		m.debtors = finance.BuildDebtors(recv, finance.BuildDues(bills, skips, src.Settings, m.entries, today), m.entries, today)
	}
	if gs, ok := src.Store.(growth.Store); ok {
		marks, err := gs.GrowthMarks(ctx)
		if err != nil {
			return nil, fmt.Errorf("growth: %w", err)
		}
		at := src.Now
		if !m.Running {
			at = to.Add(-time.Second)
		} else if !src.Inv.CollectedAt.IsZero() {
			// The last reading is newer than the marks, or the first one.
			for _, f := range growth.Marks(src.Inv, src.Loc) {
				marks = append(slices.DeleteFunc(marks, func(x growth.Mark) bool { return x.Month == f.Month && x.Source == f.Source }), f)
			}
		}
		rep := growth.Build(marks, growth.Options{Now: at, Loc: src.Loc, Months: 1, Sources: growth.Sources(src.Inv)})
		if n := len(rep.Months); n > 0 && rep.Months[n-1].Known {
			m.growth = &rep.Months[n-1]
		}
	}
	st, ok := src.Store.(status.Store)
	if !ok {
		return m, nil
	}
	notices, err := st.Notices(ctx)
	if err != nil {
		return nil, fmt.Errorf("notices: %w", err)
	}
	for _, n := range notices {
		cancelled := n.ClosedAt != nil && n.ClosedAt.Before(n.StartsAt)
		if n.Kind == status.KindIncident && !cancelled && !n.StartsAt.Before(from) && n.StartsAt.Before(to) {
			m.notices = append(m.notices, n)
		}
	}
	slices.SortStableFunc(m.notices, func(a, b status.Notice) int { return a.StartsAt.Compare(b.StartsAt) })
	if ss, ok := src.Store.(sla.Store); ok {
		if err := m.promises(ctx, st, ss, notices, from, to); err != nil {
			return nil, fmt.Errorf("sla: %w", err)
		}
	}
	return m, nil
}

func (m *Month) promises(ctx context.Context, st status.Store, ss sla.Store, notices []status.Notice, from, to time.Time) error {
	commitments, err := ss.SLACommitments(ctx)
	if err != nil || len(commitments) == 0 {
		return err
	}
	exclusions, err := ss.SLAExclusions(ctx)
	if err != nil {
		return err
	}
	comps, err := st.StatusComponents(ctx)
	if err != nil {
		return err
	}
	periods, err := st.Periods(ctx, from)
	if err != nil {
		return err
	}
	for _, c := range commitments {
		if c.Until != nil && !c.Until.After(from) || !c.Since.Before(to) {
			continue
		}
		for _, comp := range comps {
			if !slices.Contains(c.Components, comp.ID) {
				continue
			}
			r := sla.Compute(c, comp, periods, notices, exclusions, from, to, m.src.Now)
			got, share := "pas mesuré", "0 %"
			if v, ok := r.Availability(); ok {
				got = sla.Percent(v)
			}
			if v, ok := r.Coverage(); ok {
				share = sla.Percent(v)
			}
			m.sla = append(m.sla, []string{c.Name + " · " + comp.Name, sla.Percent(c.Target), got, share})
		}
	}
	return nil
}

var months = [...]string{"", "janvier", "février", "mars", "avril", "mai", "juin", "juillet", "août", "septembre", "octobre", "novembre", "décembre"}

// Label writes "novembre 2026".
func Label(t time.Time) string { return fmt.Sprintf("%s %d", months[t.Month()], t.Year()) }

// Sections builds the parts asked for.
func (m *Month) Sections(list []string) []Section {
	var out []Section
	for _, p := range Sections {
		if !slices.Contains(list, p.Key) {
			continue
		}
		s := Section{Key: p.Key, Title: p.Label, Named: p.Key == "debtors" || p.Key == "sla" || p.Key == "incidents"}
		switch p.Key {
		case "result":
			m.result(&s)
		case "offers":
			m.offers(&s)
		case "machines":
			m.machines(&s)
		case "purchases":
			m.purchases(&s)
		case "customers":
			m.customers(&s)
		case "debtors":
			m.owed(&s)
		case "sla":
			s.Head, s.Rows = []string{"Engagement", "Promis", "Mesuré", "Part du mois mesurée"}, m.sla
			if len(s.Rows) == 0 {
				s.Note = "Aucun engagement de disponibilité ce mois-ci."
			}
		case "incidents":
			m.incidents(&s)
		}
		out = append(out, s)
	}
	return out
}

func (m *Month) row(month time.Time, f finance.Filter) finance.MonthRow {
	f.From, f.To = month, month
	return finance.BuildReport(m.entries, m.src.Settings, f).Rows[0]
}

func (m *Month) result(s *Section) {
	// Before the first entry, nothing is known: a zero would be a false figure.
	var opened time.Time
	for _, e := range m.entries {
		if opened.IsZero() || e.Date.Before(opened) {
			opened = e.Date.Time
		}
	}
	cols := []time.Time{m.First, m.First.AddDate(0, -1, 0), m.First.AddDate(-1, 0, 0)}
	s.Head = []string{"Ligne"}
	rows := make([]*finance.MonthRow, len(cols))
	for i, c := range cols {
		s.Head = append(s.Head, Label(c))
		if !opened.IsZero() && opened.Before(c.AddDate(0, 1, 0)) {
			r := m.row(c, finance.Filter{})
			rows[i] = &r
		}
	}
	for _, l := range []struct {
		name string
		of   func(finance.MonthRow) finance.Cents
	}{
		{"Chiffre d'affaires", func(r finance.MonthRow) finance.Cents { return r.Turnover }},
		{"Cotisations estimées", func(r finance.MonthRow) finance.Cents { return -r.Contributions }},
		{"CFE, part du mois", func(r finance.MonthRow) finance.Cents { return -r.CFE }},
		{"Machines", func(r finance.MonthRow) finance.Cents { return -r.NodeCosts }},
		{"Charges régulières", func(r finance.MonthRow) finance.Cents { return -r.Recurring }},
		{"Achats", func(r finance.MonthRow) finance.Cents { return -r.Purchases }},
		{"Frais variables", func(r finance.MonthRow) finance.Cents { return -r.Variable }},
		{"Résultat", func(r finance.MonthRow) finance.Cents { return r.Result }},
	} {
		line := []string{l.name}
		for _, r := range rows {
			if r == nil {
				line = append(line, "—")
			} else {
				line = append(line, l.of(*r).String())
			}
		}
		s.Rows = append(s.Rows, line)
	}
	if rows[0] == nil {
		s.Note = "Rien n'était encore inscrit dans le livre ce mois-là."
	}
}

// of lists the entries of the month.
func (m *Month) of(kind finance.Kind) []finance.Entry {
	next := m.First.AddDate(0, 1, 0)
	return slices.DeleteFunc(slices.Clone(m.entries), func(e finance.Entry) bool {
		return e.Kind != kind || e.Date.Before(m.First) || !e.Date.Before(next)
	})
}

// sums totals the entries by name, largest first.
func sums(entries []finance.Entry, name func(finance.Entry) string) [][]string {
	type sum struct {
		n     int
		total finance.Cents
	}
	by := map[string]sum{}
	for _, e := range entries {
		k := name(e)
		x := by[k]
		if e.Cancels == 0 && e.Amount > 0 {
			x.n++
		}
		x.total += e.Amount
		by[k] = x
	}
	var out [][]string
	for _, k := range slices.SortedFunc(maps.Keys(by), func(a, b string) int {
		return cmp.Or(cmp.Compare(by[b].total, by[a].total), strings.Compare(a, b))
	}) {
		out = append(out, []string{k, strconv.Itoa(by[k].n), by[k].total.String()})
	}
	return out
}

func (m *Month) offers(s *Section) {
	of := map[string][]string{}
	for _, o := range m.src.Settings.Offers {
		for _, p := range o.Products {
			of[p] = append(of[p], o.Name)
		}
	}
	s.Head = []string{"Offre", "Paiements", "Montant"}
	s.Rows = sums(m.of(finance.Receipt), func(e finance.Entry) string {
		seen := map[string]bool{}
		for _, p := range e.Products {
			if len(of[p]) == 1 {
				seen[of[p][0]] = true
			}
		}
		switch names := slices.Collect(maps.Keys(seen)); len(names) {
		case 0:
			return "Offre inconnue"
		case 1:
			return names[0]
		}
		return "Plusieurs offres à la fois"
	})
	if len(s.Rows) == 0 {
		s.Note = "Aucune recette ce mois-ci."
	}
}

func (m *Month) machines(s *Section) {
	s.Head = []string{"Machine", "Recettes", "Coût", "Résultat"}
	var known finance.Cents
	for _, n := range m.src.Settings.Nodes {
		r := m.row(m.First, finance.Filter{Node: n.Name})
		known += r.Turnover
		if r.Turnover == 0 && r.NodeCosts == 0 && r.Purchases == 0 {
			continue
		}
		s.Rows = append(s.Rows, []string{n.Name, r.Turnover.String(), (r.NodeCosts + r.Purchases).String(), r.Result.String()})
	}
	if rest := m.row(m.First, finance.Filter{}).Turnover - known; rest != 0 {
		s.Rows = append(s.Rows, []string{"Machine inconnue", rest.String(), "—", "—"})
	}
	s.Note = "Le résultat retire les cotisations estimées et les frais variables, pas les charges générales."
	if len(s.Rows) == 0 {
		s.Note = "Aucune machine ni recette ce mois-ci."
	}
}

func (m *Month) purchases(s *Section) {
	s.Head = []string{"Catégorie", "Achats", "Montant"}
	list := slices.DeleteFunc(m.of(finance.Purchase), func(e finance.Entry) bool { return e.Planned != "" })
	s.Rows = sums(list, func(e finance.Entry) string { return cmp.Or(e.Category, "Sans catégorie") })
	s.Note = "Les paiements des charges déjà prévues dans les réglages sont comptés avec ces charges, pas ici."
}

func (m *Month) customers(s *Section) {
	g := m.growth
	if g == nil {
		s.Note = "Cairn n'a pas lu toute la facturation ce mois-là."
		return
	}
	s.Head = []string{"À la fin du mois", "Présents", "Arrivés", "Partis"}
	came := func(n int) string {
		if !g.Compared {
			return "—"
		}
		return strconv.Itoa(n)
	}
	s.Rows = [][]string{
		{"Clients", strconv.Itoa(g.Customers), came(g.NewCustomers), came(g.LostCustomers)},
		{"Services", strconv.Itoa(g.Services), came(g.NewServices), came(g.LostServices)},
	}
}

func (m *Month) owed(s *Section) {
	s.Head = []string{"Client", "Retard", "Reste à payer"}
	var total finance.Cents
	for _, d := range m.debtors {
		late := "—"
		if d.DaysLate > 0 {
			late = fmt.Sprintf("%d j", d.DaysLate)
		}
		s.Rows = append(s.Rows, []string{d.Party, late, d.Total.String()})
		total += d.Total
	}
	if len(s.Rows) == 0 {
		s.Note = "Aucun impayé connu."
		return
	}
	s.Rows = append(s.Rows, []string{"Total", "", total.String()})
	s.Note = "Ce qui reste à payer le " + m.Made.In(m.src.Loc).Format("02/01/2006") + ", pas à la fin du mois."
}

func (m *Month) incidents(s *Section) {
	s.Head = []string{"Incident", "Début", "Durée"}
	for _, n := range m.notices {
		length := "en cours"
		if n.ClosedAt != nil {
			length = duration(n.ClosedAt.Sub(n.StartsAt))
		}
		s.Rows = append(s.Rows, []string{n.Title, n.StartsAt.In(m.src.Loc).Format("02/01/2006 15:04"), length})
	}
	if len(s.Rows) == 0 {
		s.Note = "Aucun incident déclaré ce mois-ci."
	}
}

func duration(d time.Duration) string {
	min := int(d.Round(time.Minute).Minutes())
	if min < 60 {
		return fmt.Sprintf("%d min", min)
	}
	return fmt.Sprintf("%d h %02d", min/60, min%60)
}
