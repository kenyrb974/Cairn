package finance

import (
	"fmt"
	"sort"
	"time"
)

// Filter narrows the report. Empty fields mean "all".
type Filter struct {
	From, To time.Time // months, inclusive
	Source   string    // e.g. clientxcms:main
	Node     string    // NodeCost.Name: revenue and costs of that machine only
	Offer    string    // Offer.Name
	Category string    // purchases category
}

type MonthRow struct {
	Month         time.Time `json:"month"`
	Receipts      int       `json:"receipts"`
	Turnover      Cents     `json:"turnover"`
	Rate          float64   `json:"rate"`
	Contributions Cents     `json:"contributions"`
	CFE           Cents     `json:"cfe"`
	NodeCosts     Cents     `json:"node_costs"`
	Recurring     Cents     `json:"recurring"`
	Purchases     Cents     `json:"purchases"`
	Variable      Cents     `json:"variable"`
	Result        Cents     `json:"result"`
	Cumulative    Cents     `json:"cumulative"`
	BreakEven     Cents     `json:"break_even"`
	BreakEvenGap  Cents     `json:"break_even_gap"` // turnover - break-even
}

type Report struct {
	Rows      []MonthRow `json:"rows"`
	Total     MonthRow   `json:"total"`
	Alerts    []string   `json:"alerts"`
	Notes     []string   `json:"notes"`
	AvgTicket Cents      `json:"avg_ticket"` // to express break-even in clients
}

func monthOf(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC) }

// BuildReport computes one row per month between f.From and f.To.
// entries is the whole ledger: CFE needs turnover of earlier years.
func BuildReport(entries []Entry, s *Settings, f Filter) Report {
	var rep Report
	from, to := monthOf(f.From), monthOf(f.To)
	if to.Before(from) {
		return rep
	}

	offerProducts := map[string]bool{}
	for _, o := range s.Offers {
		if o.Name == f.Offer {
			for _, p := range o.Products {
				offerProducts[p] = true
			}
		}
	}
	matchReceipt := func(e Entry) bool {
		if f.Source != "" && e.Source != f.Source {
			return false
		}
		if f.Node != "" && e.Node != f.Node {
			return false
		}
		if f.Offer != "" {
			ok := false
			for _, p := range e.Products {
				ok = ok || offerProducts[p]
			}
			if !ok {
				return false
			}
		}
		return true
	}
	matchPurchase := func(e Entry) bool {
		if e.Planned != "" {
			return false // counted as a node or recurring cost already
		}
		if f.Category != "" && e.Category != f.Category {
			return false
		}
		if f.Node != "" && e.Node != f.Node {
			return false
		}
		return f.Source == "" && f.Offer == ""
	}
	// General costs (recurring, CFE) are not attributable to one node,
	// offer or source: left out when such a filter is set.
	general := f.Node == "" && f.Offer == "" && f.Source == ""
	if !general {
		rep.Notes = append(rep.Notes, "filtre actif : charges générales (CFE, charges récurrentes) exclues")
	}

	yearly := yearlyTurnover(entries)
	var cum Cents
	var tickets, ticketSum int64
	for m := from; !m.After(to); m = m.AddDate(0, 1, 0) {
		row := MonthRow{Month: m, Rate: s.Rate(m)}
		for _, e := range entries {
			if monthOf(e.Date.Time) != m {
				continue
			}
			switch {
			case e.Kind == Receipt && matchReceipt(e):
				row.Turnover += e.Amount
				if e.Cancels == 0 && e.Amount > 0 {
					row.Receipts++
					tickets++
					ticketSum += int64(e.Amount)
				}
			case e.Kind == Purchase && matchPurchase(e):
				row.Purchases += e.Amount
			}
		}
		row.Contributions = row.Turnover.MulPct(row.Rate)
		row.Variable = row.Turnover.MulPct(s.VariableCostPct)
		for _, n := range s.Nodes {
			// All nodes in the general view; only the selected one with -node.
			if active(n.Since, n.Until, m) && (general || f.Node == n.Name) {
				row.NodeCosts += n.Monthly()
			}
		}
		if general {
			for _, r := range s.Recurring {
				if active(r.Since, r.Until, m) && (f.Category == "" || f.Category == r.Category) {
					row.Recurring += r.Monthly
				}
			}
			row.CFE = cfeMonthly(s, m.Year(), yearly)
		}
		fixed := row.NodeCosts + row.Recurring + row.CFE + row.Purchases
		row.Result = row.Turnover - row.Contributions - row.Variable - fixed
		cum += row.Result
		row.Cumulative = cum
		margin := 1 - row.Rate/100 - s.VariableCostPct/100
		if margin > 0 {
			row.BreakEven = Cents(float64(fixed)/margin + 0.5)
		}
		row.BreakEvenGap = row.Turnover - row.BreakEven
		rep.Rows = append(rep.Rows, row)

		t := &rep.Total
		t.Receipts += row.Receipts
		t.Turnover += row.Turnover
		t.Contributions += row.Contributions
		t.CFE += row.CFE
		t.NodeCosts += row.NodeCosts
		t.Recurring += row.Recurring
		t.Purchases += row.Purchases
		t.Variable += row.Variable
		t.Result += row.Result
		t.BreakEven += row.BreakEven
	}
	rep.Total.Cumulative = cum
	rep.Total.BreakEvenGap = rep.Total.Turnover - rep.Total.BreakEven
	if tickets > 0 {
		rep.AvgTicket = Cents(ticketSum / tickets)
	}
	if general {
		rep.Alerts = thresholdAlerts(s, yearly, from, to)
	}
	return rep
}

// yearlyTurnover sums receipts per calendar year (all sources).
func yearlyTurnover(entries []Entry) map[int]Cents {
	y := map[int]Cents{}
	for _, e := range entries {
		if e.Kind == Receipt {
			y[e.Date.Year()] += e.Amount
		}
	}
	return y
}

// CFEAnnual estimates the CFE for a year. Rules (service-public.fr F23999,
// 2026): nothing the creation year; exempt if N-2 turnover ≤ 5 000 €;
// base halved the second year; CCI tax 1.12 % of the base; 1 % fees.
func CFEAnnual(s *Settings, year int, yearly map[int]Cents) (Cents, string) {
	created := s.CreationDate.Year()
	if year <= created {
		return 0, "année de création : pas de CFE"
	}
	n2 := yearly[year-2]
	if year-2 < created {
		// Created in N-1: first year turnover brought to 12 months.
		first := yearly[created]
		months := 12 - int(s.CreationDate.Month()) + 1
		n2 = Cents(int64(first) * 12 / int64(months))
	}
	if n2 <= 500000 {
		return 0, fmt.Sprintf("CA de référence %s ≤ 5 000 € : exonéré", n2)
	}
	if s.CFE.LastAmount != nil {
		return *s.CFE.LastAmount, "montant du dernier avis de CFE"
	}
	if s.CFE.MinimumBase == nil || s.CFE.CommuneRate <= 0 {
		return 0, cfeUnknown + " : renseigne last_amount ou minimum_base + commune_rate"
	}
	base := *s.CFE.MinimumBase
	note := "base minimum × taux communal"
	if year == created+1 {
		base /= 2
		note += ", base réduite de 50 % (2e année)"
	}
	tax := base.MulPct(s.CFE.CommuneRate) + base.MulPct(1.12)
	return tax + tax.MulPct(1), note
}

// cfeUnknown starts the note of CFEAnnual when the settings lack the figures.
const cfeUnknown = "CFE non estimée"

func cfeMonthly(s *Settings, year int, yearly map[int]Cents) Cents {
	a, _ := CFEAnnual(s, year, yearly)
	return Cents((int64(a) + 6) / 12)
}

func thresholdAlerts(s *Settings, yearly map[int]Cents, from, to time.Time) []string {
	var out []string
	years := []int{}
	for y := from.Year(); y <= to.Year(); y++ {
		years = append(years, y)
	}
	sort.Ints(years)
	for _, y := range years {
		ca := yearly[y]
		check := func(limit Cents, label string) {
			if limit <= 0 {
				return
			}
			switch {
			case ca >= limit:
				out = append(out, fmt.Sprintf("%d : CA %s, %s (%s) dépassé", y, ca, label, limit))
			case ca >= limit.MulPct(80):
				out = append(out, fmt.Sprintf("%d : CA %s, plus de 80 %% du %s (%s)", y, ca, label, limit))
			}
		}
		check(s.MicroCeiling, "plafond micro-entreprise")
		check(s.VATFranchise, "seuil de franchise de TVA")
	}
	return out
}
