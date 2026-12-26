package web

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/finance"
)

// --- report ---------------------------------------------------------------

type financeData struct {
	Setup     bool   // the finance settings are missing or wrong
	Problem   string // why the figures cannot be shown
	Hint      string
	Report    finance.Report
	Rows      []monthView
	Chart     chart
	KPIs      []kpi
	Payback   []kpi // on its own line; empty when unknown
	CFE       []cfeLine
	Rate      string
	Activity  string
	VL        bool
	Filtered  bool
	Years     []option
	Nodes     []option
	Offers    []option
	Sources   []option
	Cats      []option
	From, To  string // YYYY-MM
	CSV       string
	Settings  *finance.Settings
	NodeCosts []finance.NodeCost
}

type monthView struct {
	finance.MonthRow
	Future  bool
	Current bool
}

type cfeLine struct {
	Year   int           `json:"year"`
	Amount finance.Cents `json:"amount"`
	Note   string        `json:"note"`
}

func (s *Server) financeFilter(r *http.Request) (finance.Filter, error) {
	qv := r.URL.Query()
	f := finance.Filter{Source: qv.Get("source"), Node: qv.Get("node"), Offer: qv.Get("offer"), Category: qv.Get("category")}
	now := s.Now().In(s.Loc)
	year := now.Year()
	if y := qv.Get("year"); y != "" {
		v, err := strconv.Atoi(y)
		if err != nil || v < 2000 || v > 2100 {
			return f, fmt.Errorf("année %q invalide", y)
		}
		year = v
	}
	f.From = time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	f.To = time.Date(year, 12, 1, 0, 0, 0, 0, time.UTC)
	if from := qv.Get("from"); from != "" {
		t, err := time.Parse("2006-01", from)
		if err != nil {
			return f, fmt.Errorf("mois de début %q invalide", from)
		}
		f.From, f.To = t, t.AddDate(0, 11, 0)
		if to := qv.Get("to"); to != "" {
			t2, err := time.Parse("2006-01", to)
			if err != nil {
				return f, fmt.Errorf("mois de fin %q invalide", to)
			}
			f.To = t2
		}
	}
	if f.To.Before(f.From) {
		return f, fmt.Errorf("la période se termine avant de commencer")
	}
	if f.To.Sub(f.From) > 10*366*24*time.Hour {
		return f, fmt.Errorf("période trop longue (10 ans au plus)")
	}
	return f, nil
}

func (s *Server) financeInputs(r *http.Request) (*finance.Settings, []finance.Entry, string, string) {
	ls, ok := s.ledgerStore()
	if !ok {
		return nil, nil, "Le stockage configuré ne contient pas de livre de recettes.", "Le suivi financier nécessite MongoDB."
	}
	settings, err := s.settings()
	if err != nil {
		return nil, nil, "La configuration des finances est invalide : " + err.Error(), "Un administrateur peut la corriger dans Réglages, Configuration, Finances."
	}
	if settings == nil {
		return nil, nil, "Les finances ne sont pas encore réglées.", "Un administrateur les remplit dans Réglages, Configuration, Finances : activité, machines, offres et charges."
	}
	entries, err := ls.Entries(r.Context(), finance.EntryFilter{})
	if err != nil {
		s.Logf("web: ledger: %v", err)
		return nil, nil, "Le livre de recettes n'a pas pu être lu.", "Le détail est dans le journal du serveur cairn web."
	}
	return settings, entries, "", ""
}

func (s *Server) financeReport(w http.ResponseWriter, r *http.Request) {
	_, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v := view{Title: "Rentabilité", Nav: "finance", Snapshot: snap}
	d := financeData{}
	settings, entries, problem, hint := s.financeInputs(r)
	if problem != "" {
		d.Problem, d.Hint, d.Setup = problem, hint, settings == nil && s.Settings != nil
		v.Data = d
		s.render(w, r, http.StatusOK, "finance", v)
		return
	}
	f, err := s.financeFilter(r)
	if err == nil {
		err = checkFilter(settings, f)
	}
	if err != nil {
		d.Problem = err.Error()
		v.Data = d
		s.render(w, r, http.StatusBadRequest, "finance", v)
		return
	}
	rep := finance.BuildReport(entries, settings, f)
	now := s.Now().In(s.Loc)
	cur := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	d.Report, d.Settings = rep, settings
	d.Filtered = f.Node != "" || f.Offer != "" || f.Source != "" || f.Category != ""
	for _, row := range rep.Rows {
		d.Rows = append(d.Rows, monthView{MonthRow: row, Future: row.Month.After(cur), Current: row.Month.Equal(cur)})
	}
	d.Chart = buildChart(d.Rows)
	n := len(rep.Rows)
	if n > 0 {
		d.Rate = rateLabel(rep.Rows[n-1].Rate)
	}
	d.Activity, d.VL = activityLabel(settings.Activity), settings.VersementLiberatoire
	var avgBE finance.Cents
	if n > 0 {
		avgBE = finance.Cents(int64(rep.Total.BreakEven) / int64(n))
	}
	resultTone := "ok"
	if rep.Total.Result < 0 {
		resultTone = "bad"
	}
	beSub := "de CA par mois pour couvrir les charges"
	if rep.AvgTicket > 0 && avgBE > 0 {
		clients := (int64(avgBE) + int64(rep.AvgTicket) - 1) / int64(rep.AvgTicket)
		beSub = fmt.Sprintf("soit %d paiement%s au ticket moyen de %s", clients, plural(int(clients)), rep.AvgTicket)
	}
	d.KPIs = []kpi{
		{Label: "Chiffre d'affaires", Value: rep.Total.Turnover.String(), Sub: num(rep.Total.Receipts) + " paiement" + plural(rep.Total.Receipts), Icon: "receipt"},
		{Label: "Cotisations URSSAF", Value: rep.Total.Contributions.String(), Sub: "taux " + d.Rate, Icon: "shield"},
		{Label: "Résultat", Value: rep.Total.Result.String(), Sub: "après cotisations, CFE et charges", Tone: resultTone, Icon: "chart"},
		{Label: "Seuil de rentabilité", Value: avgBE.String(), Sub: beSub, Icon: "arrow"},
	}
	if p, ok := finance.BuildPayback(entries, settings, s.today()); ok && !d.Filtered {
		d.Payback = []kpi{paybackKPI(p)}
	}
	if !d.Filtered && n > 0 {
		yearly := finance.YearlyTurnover(entries)
		for y := rep.Rows[0].Month.Year(); y <= rep.Rows[n-1].Month.Year(); y++ {
			a, note := finance.CFEAnnual(settings, y, yearly)
			d.CFE = append(d.CFE, cfeLine{Year: y, Amount: a, Note: note})
		}
	}

	qv := r.URL.Query()
	years := map[int]bool{now.Year(): true}
	for _, e := range entries {
		years[e.Date.Year()] = true
	}
	ys := make([]int, 0, len(years))
	for y := range years {
		ys = append(ys, y)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(ys)))
	selYear := strconv.Itoa(f.From.Year())
	for _, y := range ys {
		d.Years = append(d.Years, option{Value: strconv.Itoa(y), Label: strconv.Itoa(y), Selected: qv.Get("from") == "" && strconv.Itoa(y) == selYear})
	}
	if qv.Get("from") != "" {
		d.From, d.To = f.From.Format("2006-01"), f.To.Format("2006-01")
	}
	d.Nodes = []option{{Value: "", Label: "Tous les nodes", Selected: f.Node == ""}}
	for _, nc := range settings.Nodes {
		label := nc.Name
		if nc.Panel != "" {
			label += " · " + systemLabel(nc.Panel)
		}
		d.Nodes = append(d.Nodes, option{Value: nc.Name, Label: label, Selected: nc.Name == f.Node})
	}
	d.Offers = []option{{Value: "", Label: "Toutes les offres", Selected: f.Offer == ""}}
	for _, o := range settings.Offers {
		d.Offers = append(d.Offers, option{Value: o.Name, Label: o.Name, Selected: o.Name == f.Offer})
	}
	srcs, cats := map[string]bool{}, map[string]bool{}
	for _, e := range entries {
		if e.Kind == finance.Receipt && e.Source != "" {
			srcs[e.Source] = true
		}
		if e.Kind == finance.Purchase && e.Category != "" {
			cats[e.Category] = true
		}
	}
	for _, rc := range settings.Recurring {
		if rc.Category != "" {
			cats[rc.Category] = true
		}
	}
	d.Sources = append([]option{{Value: "", Label: "Toutes les sources", Selected: f.Source == ""}}, sortedOptions(srcs, f.Source, sourceLabel)...)
	d.Cats = append([]option{{Value: "", Label: "Toutes les catégories", Selected: f.Category == ""}}, sortedOptions(cats, f.Category, nil)...)
	d.CSV = "/facturation/rentabilite.csv"
	if r.URL.RawQuery != "" {
		d.CSV += "?" + r.URL.RawQuery
	}
	d.NodeCosts = settings.Nodes
	v.Data = d
	s.render(w, r, http.StatusOK, "finance", v)
}

func sortedOptions(set map[string]bool, current string, label func(string) string) []option {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]option, 0, len(keys))
	for _, k := range keys {
		l := k
		if label != nil {
			l = label(k)
		}
		out = append(out, option{Value: k, Label: l, Selected: k == current})
	}
	return out
}

// sourceLabel turns "clientxcms:main" into "main · ClientXCMS".
func sourceLabel(src string) string {
	system, inst, ok := strings.Cut(src, ":")
	if !ok {
		return systemLabel(src)
	}
	return inst + " · " + systemLabel(system)
}

func activityLabel(a string) string {
	switch a {
	case "bic_services":
		return "BIC, prestations de services"
	case "bic_sales":
		return "BIC, ventes de marchandises"
	case "bnc":
		return "BNC, profession libérale"
	case "bnc_cipav":
		return "BNC, Cipav"
	}
	return a
}

func checkFilter(s *finance.Settings, f finance.Filter) error {
	if f.Node != "" {
		ok := false
		for _, n := range s.Nodes {
			ok = ok || n.Name == f.Node
		}
		if !ok {
			return fmt.Errorf("node %q inconnu dans la configuration des finances", f.Node)
		}
	}
	if f.Offer != "" {
		ok := false
		for _, o := range s.Offers {
			ok = ok || o.Name == f.Offer
		}
		if !ok {
			return fmt.Errorf("offre %q inconnue dans la configuration des finances", f.Offer)
		}
	}
	return nil
}

func (s *Server) financeReportCSV(w http.ResponseWriter, r *http.Request) {
	settings, entries, problem, _ := s.financeInputs(r)
	if problem != "" {
		http.Error(w, problem, http.StatusConflict)
		return
	}
	f, err := s.financeFilter(r)
	if err == nil {
		err = checkFilter(settings, f)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	rep := finance.BuildReport(entries, settings, f)
	name := fmt.Sprintf("cairn-rentabilite-%s_%s.csv", f.From.Format("2006-01"), f.To.Format("2006-01"))
	csvHeaders(w, name)
	if r.Method == http.MethodHead {
		return
	}
	if err := finance.WriteReportCSV(w, rep); err != nil {
		s.Logf("web: csv: %v", err)
	}
}

func csvHeaders(w http.ResponseWriter, filename string) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Cache-Control", "no-store")
}

// --- chart ----------------------------------------------------------------

// chart is a server-drawn SVG: turnover and result bars, break-even line.
type chart struct {
	W, H, Left, Top, PlotW, PlotH int
	ZeroY                         int
	Ticks                         []chartTick
	Groups                        []chartGroup
	Line                          string // polyline points of the break-even
	Dots                          []chartDot
	Empty                         bool
}

type chartTick struct {
	Y     int
	Label string
}

type chartGroup struct {
	X, LabelX        int
	Label            string
	TurnY, TurnH     int
	ResY, ResH       int
	BarW             int
	ResX             int
	ResNeg, Future   bool
	Turnover, Result finance.Cents
	BreakEven        finance.Cents
	Title            string
}

type chartDot struct{ X, Y int }

func buildChart(rows []monthView) chart {
	c := chart{W: 960, H: 300, Left: 76, Top: 16}
	c.PlotW, c.PlotH = c.W-c.Left-16, c.H-c.Top-36
	if len(rows) == 0 {
		c.Empty = true
		return c
	}
	var hi, lo finance.Cents
	for _, r := range rows {
		hi = max(hi, r.Turnover, r.BreakEven, r.Result)
		lo = min(lo, r.Result, r.Turnover)
	}
	if hi == 0 && lo == 0 {
		c.Empty = true
	}
	step := niceStep(int64(hi-lo), 4)
	top := finance.Cents(ceilTo(int64(hi), step))
	bottom := finance.Cents(-ceilTo(int64(-lo), step))
	if top == bottom {
		top = bottom + finance.Cents(step)
	}
	span := float64(top - bottom)
	y := func(v finance.Cents) int { return c.Top + int(float64(top-v)/span*float64(c.PlotH)+0.5) }
	c.ZeroY = y(0)
	for v := bottom; v <= top; v += finance.Cents(step) {
		c.Ticks = append(c.Ticks, chartTick{Y: y(v), Label: shortEUR(v)})
	}
	slot := c.PlotW / len(rows)
	barW := max(4, min(28, slot*3/10))
	var pts []string
	for i, r := range rows {
		x := c.Left + i*slot
		g := chartGroup{X: x + slot/2 - barW - 1, LabelX: x + slot/2, Label: monthsFR[r.Month.Month()], BarW: barW,
			Future: r.Future, Turnover: r.Turnover, Result: r.Result, BreakEven: r.BreakEven}
		g.ResX = g.X + barW + 2
		g.TurnY, g.TurnH = span2(y(r.Turnover), c.ZeroY)
		g.ResY, g.ResH = span2(y(r.Result), c.ZeroY)
		g.ResNeg = r.Result < 0
		g.Title = fmt.Sprintf("%s : CA %s, résultat %s, seuil %s", monthLabel(r.Month), r.Turnover, r.Result, r.BreakEven)
		c.Groups = append(c.Groups, g)
		by := y(r.BreakEven)
		pts = append(pts, fmt.Sprintf("%d,%d", x+slot/2, by))
		c.Dots = append(c.Dots, chartDot{X: x + slot/2, Y: by})
	}
	c.Line = strings.Join(pts, " ")
	return c
}

func span2(a, b int) (int, int) {
	if a > b {
		a, b = b, a
	}
	return a, max(b-a, 1)
}

// niceStep picks 1, 2 or 5 × 10^k so that span fits in about n steps.
func niceStep(span int64, n int64) int64 {
	if span <= 0 {
		return 10000 // 100 €
	}
	raw := span / n
	mag := int64(1)
	for mag*10 <= raw {
		mag *= 10
	}
	for _, m := range []int64{1, 2, 5, 10} {
		if m*mag >= raw {
			return m * mag
		}
	}
	return 10 * mag
}

func ceilTo(v, step int64) int64 {
	if v <= 0 {
		return 0
	}
	return (v + step - 1) / step * step
}

// shortEUR formats an axis label: "1,2 k€", "350 €".
func shortEUR(c finance.Cents) string {
	e := int64(c) / 100
	neg := e < 0
	if neg {
		e = -e
	}
	var s string
	switch {
	case e >= 1000 && e%1000 == 0:
		s = fmt.Sprintf("%d k€", e/1000)
	case e >= 1000:
		s = strings.Replace(fmt.Sprintf("%.1f k€", float64(e)/1000), ".", ",", 1)
	default:
		s = fmt.Sprintf("%d €", e)
	}
	if neg {
		s = "−" + s
	}
	return s
}

// --- ledger ---------------------------------------------------------------

type ledgerData struct {
	Problem, Hint string
	Kind          finance.Kind
	Rows          []finance.Entry
	Pager         pager
	Total         finance.Cents
	Count         int
	Q, From, To   string
	ChainOK       bool
	ChainErr      string
	ChainLen      int
	CSV           string
	ReceiptsURL   string
	PurchasesURL  string
	Cancelled     map[int64]bool // entries already cancelled
	Refunds       map[int64]finance.Refunds
	CanImport     bool
	JobsURL       string // the latest imports
}

func (s *Server) ledgerQuery(r *http.Request) (finance.EntryFilter, string, error) {
	qv := r.URL.Query()
	f := finance.EntryFilter{Kind: finance.Receipt}
	if k := finance.Kind(qv.Get("kind")); k == finance.Purchase || k == finance.Levy {
		f.Kind = k
	}
	for _, p := range []struct {
		key string
		dst *time.Time
	}{{"from", &f.From}, {"to", &f.To}} {
		if v := qv.Get(p.key); v != "" {
			t, err := time.Parse("2006-01-02", v)
			if err != nil {
				return f, "", fmt.Errorf("date %q invalide", v)
			}
			*p.dst = t
		}
	}
	return f, strings.ToLower(strings.TrimSpace(qv.Get("q"))), nil
}

func filterEntries(entries []finance.Entry, q string) []finance.Entry {
	if q == "" {
		return entries
	}
	out := entries[:0:0]
	for _, e := range entries {
		if contains(e.Party+" "+e.Reference+" "+e.Method+" "+e.Account+" "+e.Note+" "+e.Node+" "+e.Category+" "+e.Source, q) {
			out = append(out, e)
		}
	}
	return out
}

func (s *Server) ledger(w http.ResponseWriter, r *http.Request) {
	_, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v := view{Title: "Livre des recettes", Nav: "ledger", Snapshot: snap}
	d := ledgerData{}
	ls, ok := s.ledgerStore()
	if !ok {
		d.Problem, d.Hint = "Le stockage configuré ne contient pas de livre de recettes.", "Le suivi financier nécessite MongoDB."
		v.Data = d
		s.render(w, r, http.StatusOK, "ledger", v)
		return
	}
	f, q, err := s.ledgerQuery(r)
	if err != nil {
		d.Problem = err.Error()
		v.Data = d
		s.render(w, r, http.StatusBadRequest, "ledger", v)
		return
	}
	if f.Kind == finance.Purchase {
		v.Title = "Registre des achats"
	}
	if f.Kind == finance.Levy {
		v.Title = "Cotisations et impôts"
	}
	all, err := ls.Entries(r.Context(), finance.EntryFilter{})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d.ChainLen = len(all)
	d.Cancelled = map[int64]bool{}
	for _, e := range all {
		if e.Cancels != 0 {
			d.Cancelled[e.Cancels] = true
		}
	}
	d.Refunds = finance.RefundsBySeq(all)
	d.CanImport = s.Operator != nil
	if s.Jobs != nil {
		d.JobsURL = jobsPath
	}
	if err := finance.Verify(all); err != nil {
		d.ChainErr = err.Error()
	} else {
		d.ChainOK = true
	}
	entries, err := ls.Entries(r.Context(), f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	entries = filterEntries(entries, q)
	finance.SortBook(entries)
	for _, e := range entries {
		d.Total += e.Amount
	}
	d.Count = len(entries)
	p, lo, hi := paginate(r, len(entries), 100)
	qv := r.URL.Query()
	d.Kind, d.Rows, d.Pager = f.Kind, entries[lo:hi], p
	d.Q, d.From, d.To = qv.Get("q"), qv.Get("from"), qv.Get("to")
	d.CSV = "/facturation/livre.csv"
	if r.URL.RawQuery != "" {
		d.CSV += "?" + r.URL.RawQuery
	}
	d.ReceiptsURL = "/facturation/livre"
	d.PurchasesURL = "/facturation/livre?kind=purchase"
	v.Data = d
	s.render(w, r, http.StatusOK, "ledger", v)
}

func (s *Server) ledgerCSV(w http.ResponseWriter, r *http.Request) {
	ls, ok := s.ledgerStore()
	if !ok {
		http.Error(w, "pas de livre de recettes", http.StatusConflict)
		return
	}
	f, q, err := s.ledgerQuery(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	entries, err := ls.Entries(r.Context(), f)
	if err != nil {
		s.Logf("web: ledger: %v", err)
		http.Error(w, "livre illisible", http.StatusInternalServerError)
		return
	}
	entries = filterEntries(entries, q)
	finance.SortBook(entries)
	name := "cairn-livre-des-recettes.csv"
	if f.Kind == finance.Purchase {
		name = "cairn-registre-des-achats.csv"
	}
	if f.Kind == finance.Levy {
		name = "cairn-cotisations-et-impots.csv"
	}
	csvHeaders(w, name)
	if r.Method == http.MethodHead {
		return
	}
	if err := finance.WriteLedgerCSV(w, entries); err != nil {
		s.Logf("web: csv: %v", err)
	}
}
