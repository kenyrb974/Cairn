package finance

import (
	"math"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
)

// MachineResult is what one machine brings in and costs, brought back to one
// month, from what its services pay today.
type MachineResult struct {
	Name      string `json:"name"`                // NodeCost.Name; "" for the services without a known machine
	Inventory string `json:"inventory,omitempty"` // node reference, when linked

	Services  int `json:"services"`          // active
	Suspended int `json:"suspended"`         // on it, bringing nothing
	Unpriced  int `json:"unpriced"`          // active, with no known amount
	Assumed   int `json:"assumed,omitempty"` // placed there by their offer, not by a server

	Income        Cents `json:"income"`
	Contributions Cents `json:"contributions"`
	Fees          Cents `json:"fees"`    // payment fees
	Extra         Cents `json:"extra"`   // own cost of the offers
	Cost          Cents `json:"cost"`    // rent, licences and the rest
	General       Cents `json:"general"` // its share of the recurring charges
	Net           Cents `json:"net"`

	// BreakEven is the income it takes to pay for everything; 0 when no
	// income ever does. MustCome is the customers to add to get there, like
	// those already on it; -1 when unknown or out of reach.
	BreakEven Cents `json:"break_even"`
	MustCome  int   `json:"must_come"`

	Offers []MachineOffer `json:"offers,omitempty"`
}

// MachineOffer is what the services of one offer bring in on a machine.
type MachineOffer struct {
	Offer    string `json:"offer"` // "" : unknown
	Services int    `json:"services"`
	Income   Cents  `json:"income"`
}

// OnMachine gives the machine of a service, and whether only its offer says
// so.
func (s *Settings) OnMachine(sub Subscription) (name string, assumed bool) {
	if sub.Node != "" || sub.Offer == "" {
		return sub.Node, false
	}
	for _, o := range s.Offers {
		if o.Name == sub.Offer {
			return o.Node, o.Node != ""
		}
	}
	return "", false
}

// Machines gives the machines paid for today, the least profitable first,
// then what no machine explains.
func Machines(s *Settings, subs []Subscription, today Date) []MachineResult {
	month, rate := monthOf(today.Time), s.Rate(today.Time)
	var costs, general Cents
	for _, r := range s.Recurring {
		if active(r.Since, r.Until, month) {
			general += r.Monthly
		}
	}
	var out []*MachineResult
	at := map[string]*MachineResult{}
	for _, n := range s.Nodes {
		if active(n.Since, n.Until, month) {
			m := &MachineResult{Name: n.Name, Inventory: n.Inventory, Cost: n.Monthly()}
			costs += m.Cost
			out, at[n.Name] = append(out, m), m
		}
	}
	none := &MachineResult{}
	extra := map[string]Cents{}
	for _, o := range s.Offers {
		extra[o.Name] = o.Extra
	}
	var fee Cents
	if s.Pricing != nil {
		fee = s.Pricing.PaymentFee
	}
	for _, sub := range subs {
		name, assumed := s.OnMachine(sub)
		m := at[name]
		if m == nil {
			m, assumed = none, false
		}
		switch {
		case sub.Status == core.StatusSuspended:
			m.Suspended++
			continue
		case sub.Status != core.StatusActive:
			continue
		}
		m.Services++
		if assumed {
			m.Assumed++
		}
		if sub.Amount <= 0 {
			m.Unpriced++
		} else {
			m.Fees += Cents(math.Round(float64(fee) / float64(max(sub.Cycle, 1))))
		}
		m.Income += sub.Monthly()
		m.Extra += extra[sub.Offer]
		i := slices.IndexFunc(m.Offers, func(o MachineOffer) bool { return o.Offer == sub.Offer })
		if i < 0 {
			i = len(m.Offers)
			m.Offers = append(m.Offers, MachineOffer{Offer: sub.Offer})
		}
		m.Offers[i].Services++
		m.Offers[i].Income += sub.Monthly()
	}
	left := 1 - (rate+s.VariableCostPct)/100
	finish := func(m *MachineResult) {
		if costs > 0 {
			m.General = Cents(math.Round(float64(general) * float64(m.Cost) / float64(costs)))
		}
		fixed := m.Cost + m.General + m.Extra + m.Fees
		m.Fees += m.Income.MulPct(s.VariableCostPct)
		m.Contributions = m.Income.MulPct(rate)
		m.Net = m.Income - m.Contributions - m.Fees - m.Extra - m.Cost - m.General
		if left > 0 {
			m.BreakEven = Cents(math.Ceil(float64(fixed) / left))
		}
		m.MustCome = -1
		// What each paying customer leaves before the machine is paid.
		if paying := m.Services - m.Unpriced; m.Net >= 0 {
			m.MustCome = 0
		} else if keep := m.Net + m.Cost + m.General; paying > 0 && keep > 0 {
			m.MustCome = int(math.Ceil(float64(-m.Net) * float64(paying) / float64(keep)))
		}
		slices.SortStableFunc(m.Offers, func(a, b MachineOffer) int { return int(b.Income - a.Income) })
	}
	res := make([]MachineResult, 0, len(out)+1)
	for _, m := range out {
		finish(m)
		res = append(res, *m)
	}
	slices.SortStableFunc(res, func(a, b MachineResult) int {
		if a.Net != b.Net {
			return int(a.Net - b.Net)
		}
		return strings.Compare(a.Name, b.Name)
	})
	if none.Services > 0 || none.Suspended > 0 {
		costs = 0 // no machine, no share of the charges
		finish(none)
		res = append(res, *none)
	}
	return res
}
