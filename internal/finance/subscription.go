package finance

import (
	"math"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// Where the amount of a subscription comes from.
const (
	BasisPaid  = "paid"  // its last payment
	BasisOffer = "offer" // nothing paid yet: the price of its offer
)

// Subscription is what a service brings in: how much, how often, and when it
// is due next. The billing systems do not all give a price, so it is read
// from what the customer really paid.
type Subscription struct {
	Service  string             `json:"service"` // core.SourceRef
	Name     string             `json:"name"`
	Customer string             `json:"customer"`
	Product  string             `json:"product,omitempty"` // core.SourceRef
	Offer    string             `json:"offer,omitempty"`   // Offer.Name
	Node     string             `json:"node,omitempty"`    // NodeCost.Name
	Status   core.ServiceStatus `json:"status"`
	Due      Date               `json:"due,omitempty"`
	Cycle    int                `json:"cycle_months"` // months paid at once
	Guessed  bool               `json:"cycle_guessed,omitempty"`
	Amount   Cents              `json:"amount"` // for one cycle
	Basis    string             `json:"basis,omitempty"`
	LastPaid Date               `json:"last_paid,omitempty"`
}

// Monthly is the amount brought back to one month.
func (s Subscription) Monthly() Cents {
	return Cents(math.Round(float64(s.Amount) / float64(max(s.Cycle, 1))))
}

// daysPerMonth turns days into months.
const daysPerMonth = 365.25 / 12

func monthsBetween(a, b Date) int {
	return int(math.Round(float64(daysBetween(a, b)) / daysPerMonth))
}

// keptReceipts lists the receipts still worth something on that day, each
// reduced by what was given back.
func keptReceipts(entries []Entry, today Date) []Entry {
	given := RefundsBySeq(entries)
	var out []Entry
	for _, e := range LiveEntries(entries) {
		if e.Kind != Receipt || e.Amount <= 0 || e.Date.After(today.Time) {
			continue
		}
		if e.Amount -= given[e.Seq].Amount; e.Amount > 0 {
			out = append(out, e)
		}
	}
	slices.SortStableFunc(out, func(a, b Entry) int { return a.Date.Compare(b.Date.Time) })
	return out
}

// offersByProduct leaves out a product sold through several offers: nothing
// tells which one a service has.
func (s *Settings) offersByProduct() map[string]string {
	out, twice := map[string]string{}, map[string]bool{}
	for _, o := range s.Offers {
		for _, p := range o.Products {
			if other, ok := out[p]; ok && other != o.Name {
				twice[p] = true
			}
			out[p] = o.Name
		}
	}
	for p := range twice {
		delete(out, p)
	}
	return out
}

// offerPrices gives the price in force of each offer, per month.
func (s *Settings) offerPrices(today Date) map[string]Cents {
	out := map[string]Cents{}
	for _, q := range s.Quotes(today, s.Rate(today.Time)) {
		out[q.Offer] = q.Price
	}
	return out
}

// Subscriptions describes every service of the inventory, whatever its
// status.
func Subscriptions(inv *core.Inventory, entries []Entry, s *Settings, today Date, loc *time.Location) []Subscription {
	if inv == nil {
		return nil
	}
	type paid struct {
		on     Date
		amount Cents
	}
	payments := map[string][]paid{}
	for _, e := range keptReceipts(entries, today) {
		for _, sv := range e.Services {
			// An invoice for several services does not say what each costs.
			payments[sv] = append(payments[sv], paid{e.Date, e.Amount / Cents(len(e.Services))})
		}
	}
	att, offers, prices := newAttributor(inv, s), s.offersByProduct(), s.offerPrices(today)
	names := map[string]string{}
	for _, c := range inv.Customers {
		if c.Email != "" && c.Name != "" {
			names[c.Email] = c.Name
		}
	}
	out := make([]Subscription, 0, len(inv.Services))
	for _, sv := range inv.Services {
		ref := sv.Ref.String()
		sub := Subscription{Service: ref, Name: sv.Name, Customer: names[sv.CustomerEmail], Product: att.serviceProduct[ref], Node: att.serviceNode[ref], Status: sv.Status}
		if sub.Customer == "" {
			sub.Customer = sv.CustomerEmail
		}
		sub.Offer = offers[sub.Product]
		if !sv.DueDate.IsZero() {
			sub.Due = DayIn(sv.DueDate, loc)
		}
		list := payments[ref]
		if n := len(list); n > 0 {
			last := list[n-1]
			sub.Amount, sub.LastPaid, sub.Basis = last.amount, last.on, BasisPaid
			switch {
			case !sub.Due.IsZero() && sub.Due.After(last.on.Time):
				// What the last payment covered.
				sub.Cycle = max(1, monthsBetween(last.on, sub.Due))
				// Several periods paid one after the other on the same days
				// moved the deadline together: each one is a period.
				k := 1
				for k < n && list[n-1-k].amount == last.amount && daysBetween(list[n-1-k].on, last.on) <= twiceDays {
					k++
				}
				if k > 1 && k < n {
					if usual := max(1, monthsBetween(list[n-1-k].on, list[n-k].on)); sub.Cycle >= k*usual {
						sub.Cycle = usual
					}
				}
				// Paid ahead: the deadline is further than one period. The
				// same price as before is for the same length as before.
				if k == 1 && n > 2 && list[n-2].amount == last.amount && list[n-3].amount == last.amount {
					usual := max(1, monthsBetween(list[n-2].on, last.on), monthsBetween(list[n-3].on, list[n-2].on))
					sub.Cycle = min(sub.Cycle, usual)
				}
			case n > 1:
				sub.Cycle = max(1, monthsBetween(list[n-2].on, last.on))
			default:
				sub.Cycle, sub.Guessed = 1, true
			}
		} else {
			sub.Cycle, sub.Guessed = 1, true
			if p := prices[sub.Offer]; p > 0 {
				sub.Amount, sub.Basis = p, BasisOffer
			}
		}
		out = append(out, sub)
	}
	return out
}
