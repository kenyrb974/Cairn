package finance

import (
	"errors"
	"fmt"
	"math"
	"time"
)

// Price modes of an offer. A forced price moves only when someone types
// another one; a calculated price follows the costs, margin and rates.
const (
	PriceForced     = ""
	PriceCalculated = "calculated"
)

// Rounding rules of a calculated price. The last two round up, so that the
// margin asked for is still reached.
const (
	RoundNone = ""      // to the nearest cent
	RoundHalf = "49_99" // next price ending in ,49 or ,99
	RoundUnit = "99"    // next price ending in ,99
)

// Pricing holds what every calculated price shares. Fees in percent are
// Settings.VariableCostPct.
type Pricing struct {
	Margin     float64 `json:"margin"`      // percent of the cost
	PaymentFee Cents   `json:"payment_fee"` // fixed part of each payment
	Rounding   string  `json:"rounding,omitempty"`
}

// Reasons why no price can be computed.
const (
	MissingPricing  = "pricing"  // no margin set
	MissingSize     = "size"     // the offer has no size
	MissingNode     = "node"     // the offer has no machine
	MissingCapacity = "capacity" // its machine has no capacity to sell
	MissingRates    = "rates"    // contributions and fees eat the whole price
)

// Quote explains the price of one offer, per month.
type Quote struct {
	Offer  string  `json:"offer"`
	Node   string  `json:"node,omitempty"`
	Size   float64 `json:"size_gb"`
	Forced bool    `json:"forced"`

	Machine Cents   `json:"machine"` // share of its machine
	General Cents   `json:"general"` // share of the recurring charges
	Extra   Cents   `json:"extra"`   // cost of the offer itself
	Cost    Cents   `json:"cost"`    // sum of the three
	Margin  float64 `json:"margin"`  // percent asked for
	Rate    float64 `json:"rate"`    // contributions, percent

	Exact    Cents `json:"exact"`    // before rounding
	Computed Cents `json:"computed"` // after rounding
	Price    Cents `json:"price"`    // in force: forced or computed; 0 when unknown
	Net      Cents `json:"net"`      // left at that price once everything is paid

	Missing string `json:"missing,omitempty"` // why there is no cost or computed price
}

// NetMargin is what is really left, in percent of the cost.
func (q Quote) NetMargin() float64 {
	if q.Cost <= 0 {
		return 0
	}
	return float64(q.Net) * 100 / float64(q.Cost)
}

// Below reports a price in force under the computed one.
func (q Quote) Below() bool { return q.Missing == "" && q.Price < q.Computed }

// NextRate returns the contribution rate after the ACRE and its first day,
// or false when no change is planned.
func (s *Settings) NextRate(today Date) (Date, float64, bool) {
	if s.ACRE == nil || today.After(s.ACRE.Until.Time) {
		return Date{}, 0, false
	}
	first := Date{s.ACRE.Until.AddDate(0, 0, 1)}
	rate := s.Rate(first.Time)
	return first, rate, rate != s.ACRE.Rate
}

// Quotes prices every offer with the costs of today's month and the given
// contribution rate.
//
// A machine is shared out by the capacity meant to be sold on it: an offer
// of 6 GB on a machine selling 60 GB carries a tenth of it. Recurring
// charges follow the money: each machine carries its share of them in
// proportion to its own cost. Selling the whole capacity therefore pays
// for everything, whether the capacity is counted in memory or in disk.
func (s *Settings) Quotes(today Date, rate float64) []Quote {
	month := monthOf(today.Time)
	nodes := map[string]NodeCost{}
	var machines, general Cents
	for _, n := range s.Nodes {
		nodes[n.Name] = n
		if active(n.Since, n.Until, month) {
			machines += n.Monthly()
		}
	}
	for _, r := range s.Recurring {
		if active(r.Since, r.Until, month) {
			general += r.Monthly
		}
	}
	out := make([]Quote, 0, len(s.Offers))
	for _, o := range s.Offers {
		q := Quote{Offer: o.Name, Node: o.Node, Size: o.Size, Forced: o.PriceMode != PriceCalculated, Extra: o.Extra, Rate: rate}
		n, known := nodes[o.Node]
		switch {
		case s.Pricing == nil:
			q.Missing = MissingPricing
		case !known:
			q.Missing = MissingNode
		case o.Size <= 0:
			q.Missing = MissingSize
		case n.Capacity <= 0:
			q.Missing = MissingCapacity
		}
		if q.Forced {
			q.Price = o.Price
		}
		if q.Missing != "" {
			out = append(out, q)
			continue
		}
		share := o.Size / n.Capacity
		q.Machine = Cents(math.Round(float64(n.Monthly()) * share))
		if machines > 0 {
			q.General = Cents(math.Round(float64(general) * share * float64(n.Monthly()) / float64(machines)))
		}
		q.Cost = q.Machine + q.General + q.Extra
		q.Margin = s.Pricing.Margin
		if o.Margin != nil {
			q.Margin = *o.Margin
		}
		exact, err := priceFor(q.Cost, q.Margin, s.Pricing.PaymentFee, rate+s.VariableCostPct)
		if err != nil {
			q.Missing = MissingRates
			out = append(out, q)
			continue
		}
		q.Exact, q.Computed = exact, roundPrice(exact, s.Pricing.Rounding)
		if !q.Forced {
			q.Price = q.Computed
		}
		if q.Price > 0 {
			q.Net = q.Price - q.Price.MulPct(rate) - q.Price.MulPct(s.VariableCostPct) - s.Pricing.PaymentFee - q.Cost
		}
		out = append(out, q)
	}
	return out
}

// priceFor finds the price that leaves cost, margin and the fixed fee once
// pct percent of it is taken, to the nearest cent.
func priceFor(cost Cents, margin float64, fee Cents, pct float64) (Cents, error) {
	left := 1 - pct/100
	if left <= 0.01 {
		return 0, errors.New("contributions and fees leave nothing of the price")
	}
	p := (float64(cost)*(1+margin/100) + float64(fee)) / left
	return Cents(math.Round(p)), nil
}

func roundPrice(c Cents, rule string) Cents {
	step, end := Cents(0), Cents(0)
	switch rule {
	case RoundHalf:
		step, end = 50, 49
	case RoundUnit:
		step, end = 100, 99
	}
	if step == 0 || c <= 0 {
		return c
	}
	return (c-end+step-1)/step*step + end
}

func (s *Settings) validatePricing() []error {
	var errs []error
	if p := s.Pricing; p != nil {
		if !(p.Margin >= 0 && p.Margin <= maxMargin) || p.PaymentFee < 0 {
			errs = append(errs, fmt.Errorf("pricing: margin must be between 0 and %d, payment_fee positive", maxMargin))
		}
		if p.Rounding != RoundNone && p.Rounding != RoundHalf && p.Rounding != RoundUnit {
			errs = append(errs, fmt.Errorf("pricing.rounding %q: use 49_99, 99 or nothing", p.Rounding))
		}
	}
	capacity := map[string]float64{}
	for _, n := range s.Nodes {
		capacity[n.Name] = n.Capacity
		if !(n.Capacity >= 0 && n.Capacity <= maxSize) {
			errs = append(errs, fmt.Errorf("node %q: invalid capacity_gb", n.Name))
		}
	}
	for _, o := range s.Offers {
		if !(o.Size >= 0 && o.Size <= maxSize) || o.Extra < 0 || o.Margin != nil && !(*o.Margin >= 0 && *o.Margin <= maxMargin) {
			errs = append(errs, fmt.Errorf("offer %q: invalid size_gb, extra_cost or margin", o.Name))
		}
		switch o.PriceMode {
		case PriceForced:
		case PriceCalculated:
			if s.Pricing == nil || o.Size <= 0 || capacity[o.Node] <= 0 {
				errs = append(errs, fmt.Errorf("offer %q: a calculated price needs pricing, size_gb and a node with capacity_gb", o.Name))
			}
		default:
			errs = append(errs, fmt.Errorf("offer %q: price_mode %q: use calculated or nothing", o.Name, o.PriceMode))
		}
	}
	return errs
}

const (
	maxMargin = 1000      // percent
	maxSize   = 1_000_000 // GB
)

// Payback tells when the past losses are paid off at the current pace.
type Payback struct {
	From    time.Time `json:"from"`    // first month counted
	Balance Cents     `json:"balance"` // sum of the results since then, finished months only
	Pace    Cents     `json:"pace"`    // average result of the last months
	Over    int       `json:"over"`    // how many months the pace is averaged on
	Months  int       `json:"months"`  // left; 0 when paid off or never at this pace
}

// PaidOff: everything spent so far came back.
func (p Payback) PaidOff() bool { return p.Balance >= 0 }

// BuildPayback reads the finished months since the first ledger entry.
// It returns false while no month is over.
func BuildPayback(entries []Entry, s *Settings, today Date) (Payback, bool) {
	var first time.Time
	for _, e := range entries {
		if first.IsZero() || e.Date.Before(first) {
			first = e.Date.Time
		}
	}
	last := monthOf(today.Time).AddDate(0, -1, 0)
	if first.IsZero() || monthOf(first).After(last) {
		return Payback{}, false
	}
	rows := BuildReport(entries, s, Filter{From: first, To: last}).Rows
	p := Payback{From: monthOf(first), Balance: rows[len(rows)-1].Cumulative, Over: min(3, len(rows))}
	var sum Cents
	for _, r := range rows[len(rows)-p.Over:] {
		sum += r.Result
	}
	p.Pace = sum / Cents(p.Over)
	if p.Balance < 0 && p.Pace > 0 {
		p.Months = int((-p.Balance + p.Pace - 1) / p.Pace)
	}
	return p, true
}
