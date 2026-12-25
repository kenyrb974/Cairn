package web

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
)

// Prices of the offers, and what to declare to URSSAF. Cairn computes the
// prices; it does not write them in the billing system.

func (s *Server) pricingRoutes(mux *http.ServeMux) {
	const fin = store.PermFinance
	mux.HandleFunc("GET /facturation/prix", s.space(fin, s.prices))
	mux.HandleFunc("GET /facturation/cotisations", s.space(fin, s.contributions))
}

type quoteRow struct {
	finance.Quote
	After *finance.Quote // once the ACRE is over
}

type pricesData struct {
	Problem, Hint string
	Setup         bool
	Error         string // the trial was refused
	Rows          []quoteRow
	KPIs          []kpi
	NoPricing     bool
	Next          finance.Date // first day of the next rate
	NextRate      float64
	Below         []string // offers sold under their computed price
	Trial         bool
	Margin, Rate  string // fields of the trial
	Fee           finance.Cents
	Variable      float64
	Rounding      string
}

var missingTexts = map[string]string{
	finance.MissingPricing:  "Marge à régler",
	finance.MissingNode:     "Machine à choisir",
	finance.MissingSize:     "Taille à indiquer",
	finance.MissingCapacity: "Capacité de la machine à indiquer",
	finance.MissingRates:    "Cotisations et frais trop élevés",
}

func missingLabel(code string) string { return cmp.Or(missingTexts[code], code) }

var roundingTexts = map[string]string{
	finance.RoundNone: "Au centime près",
	finance.RoundHalf: "Au ,49 ou ,99 supérieur",
	finance.RoundUnit: "Au ,99 supérieur",
}

// parsePercent reads "30" or "10,6 %".
func parsePercent(v string, limit float64) (float64, bool) {
	p, err := strconv.ParseFloat(strings.Replace(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), "%")), ",", ".", 1), 64)
	return p, err == nil && p >= 0 && p <= limit
}

func (s *Server) prices(w http.ResponseWriter, r *http.Request) {
	_, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := pricesData{}
	status := http.StatusOK
	show := func() {
		s.render(w, r, status, "prices", view{Title: "Offres et prix", Nav: "prices", Snapshot: snap, Data: d})
	}
	st, err := s.settings()
	switch {
	case err != nil:
		d.Problem, d.Hint = "La configuration des finances est invalide : "+err.Error(), "Un administrateur peut la corriger dans Réglages, Configuration, Finances."
	case st == nil:
		d.Problem, d.Hint, d.Setup = "Les finances ne sont pas encore réglées.", "Un administrateur les remplit dans Réglages, Configuration, Finances : activité, machines, offres et charges.", s.Settings != nil
	}
	if d.Problem != "" {
		show()
		return
	}

	today := s.today()
	rate := st.Rate(today.Time)
	d.Margin, d.Rate = strings.TrimSpace(r.URL.Query().Get("marge")), strings.TrimSpace(r.URL.Query().Get("taux"))
	if d.Margin != "" || d.Rate != "" {
		trial := *st
		ok1, ok2 := true, true
		if d.Margin != "" {
			p := finance.Pricing{}
			if st.Pricing != nil {
				p = *st.Pricing
			}
			p.Margin, ok1 = parsePercent(d.Margin, 1000)
			trial.Pricing, trial.Offers = &p, slices.Clone(st.Offers)
			for i := range trial.Offers {
				trial.Offers[i].Margin = nil
			}
		}
		try := rate
		if d.Rate != "" {
			try, ok2 = parsePercent(d.Rate, 100)
		}
		if ok1 && ok2 {
			st, rate, d.Trial = &trial, try, true
		} else {
			d.Error, status = "Essai refusé : écris un pourcentage, par exemple 30 ou 10,6.", http.StatusBadRequest
		}
	}

	quotes := st.Quotes(today, rate)
	var after []finance.Quote
	if on, next, ok := st.NextRate(today); ok && d.Rate == "" {
		d.Next, d.NextRate, after = on, next, st.Quotes(today, next)
	}
	loss := 0
	for i, q := range quotes {
		row := quoteRow{Quote: q}
		if after != nil {
			row.After = &after[i]
		}
		if q.Below() {
			d.Below = append(d.Below, q.Offer)
		}
		if q.Missing == "" && q.Net < 0 {
			loss++
		}
		d.Rows = append(d.Rows, row)
	}
	d.NoPricing, d.Variable = st.Pricing == nil, st.VariableCostPct
	margin := "à régler"
	if p := st.Pricing; p != nil {
		margin, d.Fee, d.Rounding = rateLabel(p.Margin), p.PaymentFee, roundingTexts[p.Rounding]
	}
	tone := ""
	if loss > 0 {
		tone = "bad"
	}
	d.KPIs = []kpi{
		{Label: "Marge voulue", Value: margin, Sub: "en plus du coût", Icon: "chart"},
		{Label: "Taux de cotisations", Value: rateLabel(rate), Sub: "pris sur chaque vente", Icon: "shield"},
		{Label: "Sous le prix calculé", Value: num(len(d.Below)), Sub: "offres à revoir", Icon: "alert"},
		{Label: "Vendues à perte", Value: num(loss), Sub: "le prix ne couvre pas le coût", Tone: tone, Icon: "alert"},
	}
	show()
}

// priceChanges lists the calculated prices that new settings move.
func priceChanges(old, now *finance.Settings, today finance.Date) []string {
	if old == nil || now == nil {
		return nil
	}
	before := map[string]finance.Quote{}
	for _, q := range old.Quotes(today, old.Rate(today.Time)) {
		before[q.Offer] = q
	}
	var out []string
	for _, q := range now.Quotes(today, now.Rate(today.Time)) {
		if b, ok := before[q.Offer]; ok && !q.Forced && b.Price != q.Price && b.Price > 0 {
			out = append(out, fmt.Sprintf("%s passe de %s à %s.", q.Offer, b.Price, q.Price))
		}
	}
	return out
}

// --- contributions ------------------------------------------------------------

type contributionsData struct {
	Problem string
	NoRules bool
	KPIs    []kpi
	Rows    []finance.Due // latest first
}

func (s *Server) contributions(w http.ResponseWriter, r *http.Request) {
	_, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	set, err := s.loadDues(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := contributionsData{Problem: set.Problem, NoRules: set.Problem == "" && (set.Settings == nil || set.Settings.Dues == nil || set.Settings.Dues.Contributions == "")}
	var next, running *finance.Due
	for _, x := range set.Dues {
		if x.Origin != finance.OriginURSSAF {
			continue
		}
		d.Rows = append(d.Rows, x)
		switch {
		case x.Running:
			running = &x
		case x.Open() && next == nil:
			next = &x
		}
	}
	slices.Reverse(d.Rows)
	if next != nil {
		tone := ""
		if next.Late() {
			tone = "bad"
		}
		d.KPIs = append(d.KPIs,
			kpi{Label: "À déclarer maintenant", Value: next.Turnover.String(), Sub: "chiffre d'affaires encaissé", Icon: "receipt"},
			kpi{Label: "À payer", Value: next.Remaining.String(), Sub: "avant le " + next.Date.Format("02/01/2006") + ", estimation", Tone: tone, Icon: "shield"})
	}
	if running != nil {
		d.KPIs = append(d.KPIs, kpi{Label: "Période en cours", Value: running.Remaining.String(), Sub: "à mettre de côté pour l'instant", Icon: "clock"})
	}
	var paid finance.Cents
	for _, e := range set.Entries {
		if strings.HasPrefix(e.Bill, finance.OriginURSSAF+"@") && e.Date.Year() == s.today().Year() {
			paid += e.Amount
		}
	}
	d.KPIs = append(d.KPIs, kpi{Label: "Payé cette année", Value: paid.String(), Sub: "à l'URSSAF", Icon: "check"})
	s.render(w, r, http.StatusOK, "contributions", view{Title: "Cotisations", Nav: "contributions", Snapshot: snap, Data: d})
}

// ratesLabel: "10,6 %", or "10,6 % puis 21,2 %" when it changed on the way.
func ratesLabel(rates []float64) string {
	out := make([]string, len(rates))
	for i, r := range rates {
		out[i] = rateLabel(r)
	}
	return strings.Join(out, " puis ")
}

// --- payback ------------------------------------------------------------------

// paybackKPI tells how long until everything spent so far came back.
func paybackKPI(p finance.Payback) kpi {
	k := kpi{Label: "Retour sur tes frais", Icon: "clock", Sub: fmt.Sprintf("encore %s à récupérer, %s par mois en ce moment", -p.Balance, p.Pace)}
	switch {
	case p.PaidOff():
		k.Value, k.Tone, k.Sub = "Rentré", "ok", fmt.Sprintf("%s d'avance depuis %s", p.Balance, monthLabel(p.From))
	case p.Months == 0:
		k.Value, k.Tone = "Pas à ce rythme", "bad"
	case p.Months == 1:
		k.Value = "1 mois"
	default:
		k.Value = fmt.Sprintf("%d mois", p.Months)
	}
	return k
}

// --- API ----------------------------------------------------------------------

func (s *Server) apiPrices(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	st, err := s.settings()
	if err != nil {
		apiFail(w, r, http.StatusConflict, "finance_invalid", "la configuration des finances est invalide : "+err.Error())
		return
	}
	if st == nil {
		apiFail(w, r, http.StatusConflict, "finance_not_configured", "finances non réglées : remplis Réglages, Configuration, Finances dans la console")
		return
	}
	pageOf(w, r, st.Quotes(s.today(), st.Rate(s.today().Time)))
}
