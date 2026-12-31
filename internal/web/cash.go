package web

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/growth"
	"github.com/kenyrb974/cairn/internal/store"
)

// The cash forecast. It reads what Cairn already knows, and writes nothing.

const (
	cashPath     = "/facturation/tresorerie"
	controlsPath = "/facturation/controles"

	assumedLoss = 5.0 // percent a month, until two months were compared
	staleCash   = 45  // days: an older balance has drifted
	maxMoves    = 25
)

func (s *Server) cashRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+cashPath, s.space(store.PermFinance, s.cash))
	mux.HandleFunc("GET "+controlsPath, s.space(store.PermFinance, s.billingChecks))
}

var errNoFinance = errors.New("finances non réglées")

// billingFacts is what the forecast and the checks start from.
type billingFacts struct {
	Inv         *core.Inventory
	Settings    *finance.Settings
	Entries     []finance.Entry
	Bills       []finance.Bill
	Skips       []finance.Skip
	Receivables []finance.Receivables
	Subs        []finance.Subscription
}

// loadBilling gives errNoFinance without settings, and the error of the
// settings when they are invalid.
func (s *Server) loadBilling(ctx context.Context, inv *core.Inventory) (*billingFacts, error) {
	bs, ok := s.billStore()
	ls, ok2 := s.ledgerStore()
	if !ok || !ok2 {
		return nil, errNoBillStore
	}
	if inv != nil {
		inv = inv.Known() // or a silent billing system would make every figure zero
	}
	b := &billingFacts{Inv: inv}
	var err error
	if b.Settings, err = s.settings(); err != nil {
		return nil, settingsInvalid{err}
	}
	if b.Settings == nil {
		return nil, errNoFinance
	}
	if b.Entries, err = ls.Entries(ctx, finance.EntryFilter{}); err != nil {
		return nil, err
	}
	if b.Bills, err = bs.Bills(ctx); err != nil {
		return nil, err
	}
	if b.Skips, err = bs.Skips(ctx); err != nil {
		return nil, err
	}
	if b.Receivables, err = bs.Receivables(ctx); err != nil {
		return nil, err
	}
	b.Subs = finance.Subscriptions(inv, b.Entries, b.Settings, s.today(), s.Loc)
	return b, nil
}

type settingsInvalid struct{ error }

// financeProblem says why a page has no figures; false when the error is not
// about the settings.
func financeProblem(err error) (problem, hint string, ok bool) {
	var bad settingsInvalid
	switch {
	case errors.Is(err, errNoFinance):
		return "Les finances ne sont pas encore réglées.", "Un administrateur les remplit dans Réglages, Configuration, Finances : activité, machines, offres et charges.", true
	case errors.As(err, &bad):
		return "La configuration des finances est invalide : " + bad.Error(), "Un administrateur peut la corriger dans Réglages, Configuration, Finances.", true
	}
	return "", "", false
}

// serviceLoss measures how many services end each month, over six months.
func (s *Server) serviceLoss(ctx context.Context, inv *core.Inventory) (float64, bool) {
	gs, ok := s.Store.(growth.Store)
	if !ok {
		return assumedLoss, false
	}
	marks, err := gs.GrowthMarks(ctx)
	if err != nil {
		s.Logf("web: growth marks: %v", err)
		return assumedLoss, false
	}
	if loss, ok := growth.Build(marks, growth.Options{Now: s.Now(), Loc: s.Loc, Months: 7, Sources: growth.Sources(inv)}).ServiceLoss(); ok {
		return loss, true
	}
	return assumedLoss, false
}

type cashData struct {
	Problem, Hint string
	Setup         bool
	Error         string
	Periods       []option
	Balance, Loss string // fields of the form
	Trial         bool
	NoBalance     bool
	Stale         int // days since the balance was typed
	Measured      bool
	LossRate      float64
	F             finance.Forecast
	KPIs          []kpi
	Chart         trendChart
	Moves         []finance.Movement
	More          int
	Floor         finance.Cents
}

// moveLabels names the movements that have no name of their own.
var moveLabels = map[string]string{
	finance.MoveRenewal: "Renouvellement", finance.MoveInvoice: "Facture attendue", finance.MoveCharge: "Charge du mois",
	finance.MoveBill: "Facture à payer", finance.MovePurchase: "Achats habituels", finance.MoveLevy: "Cotisations et impôts",
}

func moveLabel(kind string) string { return firstNonEmpty(moveLabels[kind], kind) }

// forecast builds the forecast of a request: months, and the balance and
// loss tried in the address.
func (s *Server) forecast(ctx context.Context, b *billingFacts, months int, balance *finance.Cents, loss *float64) (finance.Forecast, bool, bool) {
	today := s.today()
	start, known := finance.CashToday(b.Settings, b.Bills, b.Entries, today)
	if balance != nil {
		start, known = *balance, true
	}
	pct, measured := 0.0, true
	if loss != nil {
		pct = *loss
	} else {
		pct, measured = s.serviceLoss(ctx, b.Inv)
	}
	return finance.BuildForecast(finance.ForecastInput{Settings: b.Settings, Entries: b.Entries, Bills: b.Bills, Skips: b.Skips, Receivables: b.Receivables,
		Subs: b.Subs, Today: today, Months: months, Start: start, Loss: pct}), known, measured
}

func forecastMonths(v string) int {
	if n, _ := strconv.Atoi(v); n == 3 || n == 12 {
		return n
	}
	return 6
}

func (s *Server) cash(w http.ResponseWriter, r *http.Request) {
	inv, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	qv := r.URL.Query()
	months := forecastMonths(qv.Get("months"))
	d := cashData{Periods: options(strconv.Itoa(months), "3", "3 prochains mois", "6", "6 prochains mois", "12", "12 prochains mois"),
		Balance: strings.TrimSpace(qv.Get("solde")), Loss: strings.TrimSpace(qv.Get("perte"))}
	status := http.StatusOK
	show := func() {
		s.render(w, r, status, "cash", view{Title: "Trésorerie", Nav: "cash", Snapshot: snap, Data: d})
	}
	b, err := s.loadBilling(r.Context(), inv)
	if err != nil {
		var ok bool
		if d.Problem, d.Hint, ok = financeProblem(err); !ok {
			s.fail(w, r, err)
			return
		}
		d.Setup = s.Settings != nil
		show()
		return
	}
	var balance *finance.Cents
	var loss *float64
	if d.Balance != "" {
		if c, err := finance.ParseEUR(d.Balance); err == nil {
			balance = &c
		} else {
			d.Error, status = "Essai refusé : écris le solde en euros, par exemple 1250,40.", http.StatusBadRequest
		}
	}
	if d.Loss != "" {
		if p, ok := parsePercent(d.Loss, 100); ok {
			loss = &p
		} else {
			d.Error, status = "Essai refusé : écris un pourcentage, par exemple 30 ou 10,6.", http.StatusBadRequest
		}
	}
	d.Trial = balance != nil || loss != nil
	var known bool
	d.F, known, d.Measured = s.forecast(r.Context(), b, months, balance, loss)
	d.NoBalance, d.LossRate = !known, d.F.Loss
	if c := b.Settings.Cash; c != nil {
		d.Floor = c.Floor
		if days := int(s.today().Sub(c.On.Time).Hours() / 24); balance == nil && days > staleCash {
			d.Stale = days
		}
	}
	d.Moves = d.F.Movements[:min(maxMoves, len(d.F.Movements))]
	d.More = len(d.F.Movements) - len(d.Moves)
	s.fillCash(&d)
	show()
}

func (s *Server) fillCash(d *cashData) {
	f := d.F
	last := f.Months[len(f.Months)-1]
	tone := func(c finance.Cents) string {
		switch {
		case d.NoBalance:
			return "" // the level means nothing, only the slope does
		case c < 0:
			return "bad"
		case c < d.Floor:
			return "warn"
		}
		return "ok"
	}
	start := kpi{Label: "Sur tes comptes aujourd'hui", Value: f.Start.String(), Sub: "estimation d'après ton dernier solde et le livre", Icon: "book"}
	switch {
	case d.NoBalance:
		start.Value, start.Sub = "—", "solde à indiquer"
	case d.Balance != "":
		start.Sub = "solde de cet essai"
	}
	d.KPIs = []kpi{start,
		{Label: "Au plus bas, si tout est renouvelé", Value: f.Low.Balance.String(), Sub: "le " + f.Low.Date.Format("02/01/2006"), Tone: tone(f.Low.Balance), Icon: "arrow"},
		{Label: "Au plus bas, version prudente", Value: f.CautiousLow.Balance.String(), Sub: "le " + f.CautiousLow.Date.Format("02/01/2006"), Tone: tone(f.CautiousLow.Balance), Icon: "alert"},
		{Label: "Fin " + monthLabel(last.Month), Value: last.End.String(), Sub: "version prudente : " + last.Cautious.String(), Icon: "chart"},
	}
	points := []trendPoint{{Label: "auj.", Title: "Aujourd'hui : " + f.Start.String(), Values: []int64{int64(f.Start), int64(f.Start)}}}
	for _, m := range f.Months {
		points = append(points, trendPoint{Label: monthsFR[m.Month.Month()],
			Title:  fmt.Sprintf("Fin %s : %s, version prudente %s", monthLabel(m.Month), m.End, m.Cautious),
			Values: []int64{int64(m.End), int64(m.Cautious)}})
	}
	d.Chart = drawTrend(points, []string{"a", "c"}, func(v int64) string { return shortEUR(finance.Cents(v)) })
}

// --- chart --------------------------------------------------------------------

// trendChart is a server-drawn SVG: one line per scenario.
type trendChart struct {
	W, H, Left, Top, PlotH int
	ZeroY, LabelY          int
	Ticks                  []chartTick
	Lines                  []linePath
	Slots                  []trendSlot
}

type trendPoint struct {
	Label, Title string
	Values       []int64
}

type trendSlot struct {
	Label, Title string
	X, W, Mid    int
	Dots         []trendDot
}

type trendDot struct {
	Class string
	Y     int
}

// drawTrend joins the points of each line; classes are the endings of the
// CSS classes line-… and dot-….
func drawTrend(points []trendPoint, classes []string, label func(int64) string) trendChart {
	c := trendChart{W: 960, H: 260, Left: 64, Top: 12}
	c.PlotH, c.LabelY = c.H-c.Top-32, c.H-10
	var hi, lo int64
	for _, p := range points {
		for _, v := range p.Values {
			hi, lo = max(hi, v), min(lo, v)
		}
	}
	step := niceStep(hi-lo, 4)
	top, bottom := ceilTo(hi, step), -ceilTo(-lo, step)
	if top == bottom {
		top += step
	}
	y := func(v int64) int {
		return c.Top + int(math.Round(float64(top-v)/float64(top-bottom)*float64(c.PlotH)))
	}
	c.ZeroY = y(0)
	for v := bottom; v <= top; v += step {
		c.Ticks = append(c.Ticks, chartTick{Y: y(v), Label: label(v)})
	}
	w := (c.W - c.Left) / max(1, len(points))
	lines := make([][]string, len(classes))
	for i, p := range points {
		sl := trendSlot{Label: p.Label, Title: p.Title, X: c.Left + i*w, W: w, Mid: c.Left + i*w + w/2}
		for k, v := range p.Values {
			sl.Dots = append(sl.Dots, trendDot{classes[k], y(v)})
			lines[k] = append(lines[k], fmt.Sprintf("%d,%d", sl.Mid, y(v)))
		}
		c.Slots = append(c.Slots, sl)
	}
	for k, pts := range lines {
		c.Lines = append(c.Lines, linePath{classes[k], strings.Join(pts, " ")})
	}
	return c
}

// --- billing checks -------------------------------------------------------------

// checkInfo explains a check to someone who does not know Cairn.
type checkInfo struct{ Title, Todo, DateLabel string }

var checkInfos = map[string]checkInfo{
	finance.CheckPaidOff:   {"Client à jour, mais service suspendu", "Vérifie qu'il a bien payé, puis réactive le service.", "Dernier paiement"},
	finance.CheckNoInvoice: {"Échéance passée, aucune facture", "Le service tourne sans être facturé : crée la facture ou arrête le service.", "Échéance"},
	finance.CheckUnpaid:    {"Facture en retard, service toujours actif", "Relance le client, ou suspends le service.", "Date limite"},
	finance.CheckNeverPaid: {"Actif depuis plus d'un mois, jamais payé", "Service offert, ou facture oubliée ?", "Début"},
	finance.CheckTwice:     {"Payé deux fois à quelques jours d'écart", "Si c'est une erreur, rembourse l'un des deux paiements.", "Second paiement"},
	finance.CheckTwoOpen:   {"Deux factures pour la même échéance", "Annule celle en trop dans ta facturation.", "Date limite"},
	finance.CheckDeadOpen:  {"Facture ouverte pour un service arrêté", "Annule la facture, ou réclame ce qui est dû.", "Date limite"},
	finance.CheckPrice:     {"Prix payé différent de l'offre", "Remise voulue, ancien tarif, ou prix à corriger ?", "Dernier paiement"},
}

type checkGroup struct {
	Code  string
	Info  checkInfo
	Tone  string
	Price bool
	Rows  []finance.Mismatch
	Total finance.Cents
}

type controlsData struct {
	Problem, Hint string
	Setup         bool
	CanRead       bool
	KPIs          []kpi
	Groups        []checkGroup
	Unread        []string
	Quiet         []checkInfo // nothing found
}

var checkTones = []string{"bad", "warn", "info"}

func (s *Server) billingChecks(w http.ResponseWriter, r *http.Request) {
	inv, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := controlsData{CanRead: s.Operator != nil}
	show := func() {
		s.render(w, r, http.StatusOK, "controls", view{Title: "Contrôles", Nav: "controls", Snapshot: snap, Data: d})
	}
	b, err := s.loadBilling(r.Context(), inv)
	if err != nil {
		var ok bool
		if d.Problem, d.Hint, ok = financeProblem(err); !ok {
			s.fail(w, r, err)
			return
		}
		d.Setup = s.Settings != nil
		show()
		return
	}
	rep := s.checkReport(b)
	d.Unread = rep.Unread
	groups := map[string]*checkGroup{}
	var order []string
	urgent := 0
	var missing finance.Cents // services running for free
	for _, m := range rep.Found {
		g := groups[m.Code]
		if g == nil {
			g = &checkGroup{Code: m.Code, Info: checkInfos[m.Code], Tone: checkTones[finance.CheckSeverity[m.Code]], Price: m.Code == finance.CheckPrice}
			groups[m.Code] = g
			order = append(order, m.Code)
		}
		g.Rows = append(g.Rows, m)
		g.Total += m.Amount
		if finance.CheckSeverity[m.Code] == 0 {
			urgent++
		}
		switch m.Code {
		case finance.CheckNoInvoice, finance.CheckUnpaid, finance.CheckNeverPaid:
			missing += m.Amount
		}
	}
	for _, c := range order {
		d.Groups = append(d.Groups, *groups[c])
	}
	for _, c := range finance.CheckCodes {
		if groups[c] == nil {
			d.Quiet = append(d.Quiet, checkInfos[c])
		}
	}
	tone := "ok"
	if urgent > 0 {
		tone = "bad"
	}
	d.KPIs = []kpi{
		{Label: "À vérifier", Value: num(len(rep.Found)), Sub: "dans tes services et tes factures", Icon: "search"},
		{Label: "À voir d'abord", Value: num(urgent), Sub: "un client lésé, ou de l'argent qui n'arrive pas", Tone: tone, Icon: "alert"},
		{Label: "Pas encore encaissé", Value: missing.String(), Sub: "services actifs, impayés ou jamais facturés", Icon: "receipt"},
	}
	show()
}

func (s *Server) checkReport(b *billingFacts) finance.CheckReport {
	return finance.CheckBilling(b.Inv, b.Subs, b.Entries, b.Receivables, b.Settings, s.today(), s.Loc)
}

// --- API ----------------------------------------------------------------------

func (s *Server) apiBilling(w http.ResponseWriter, r *http.Request) *billingFacts {
	inv, _, err := s.loadInventory(r.Context())
	if err == nil {
		var b *billingFacts
		if b, err = s.loadBilling(r.Context(), inv); err == nil {
			return b
		}
	}
	var bad settingsInvalid
	switch {
	case errors.Is(err, errNoFinance):
		apiFail(w, r, http.StatusConflict, "finance_not_configured", "finances non réglées : remplis Réglages, Configuration, Finances dans la console")
	case errors.As(err, &bad):
		apiFail(w, r, http.StatusConflict, "finance_invalid", "la configuration des finances est invalide : "+bad.Error())
	default:
		s.Logf("api: billing: %v", err)
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "données de facturation indisponibles")
	}
	return nil
}

type forecastOut struct {
	finance.Forecast
	BalanceKnown bool `json:"balance_known"` // false: start is 0, only the changes mean something
	LossMeasured bool `json:"loss_measured"`
}

func (s *Server) apiForecast(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	if b := s.apiBilling(w, r); b != nil {
		out := forecastOut{}
		out.Forecast, out.BalanceKnown, out.LossMeasured = s.forecast(r.Context(), b, forecastMonths(r.URL.Query().Get("months")), nil, nil)
		writeAPI(w, r, http.StatusOK, out)
	}
}

func (s *Server) apiChecks(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	if b := s.apiBilling(w, r); b != nil {
		writeAPI(w, r, http.StatusOK, s.checkReport(b))
	}
}
