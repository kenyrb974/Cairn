package finance

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// Billing checks: what does not add up between the services, the invoices
// and the ledger. Cairn points at them, the billing system stays right.
const (
	CheckPaidOff   = "F01" // paid, and suspended all the same
	CheckNoInvoice = "F02" // still active long after its deadline, without an invoice
	CheckUnpaid    = "F03" // still active although its invoice is very late
	CheckNeverPaid = "F04" // active for weeks, never paid, never invoiced
	CheckTwice     = "F05" // paid twice within a few days
	CheckTwoOpen   = "F06" // two open invoices for the same deadline
	CheckDeadOpen  = "F07" // open invoice for a stopped service
	CheckPrice     = "F08" // the price paid is not the one of the offer
)

// CheckSeverity ranks the checks: 0 is the most pressing.
var CheckSeverity = map[string]int{CheckPaidOff: 0, CheckNoInvoice: 0, CheckTwice: 0, CheckUnpaid: 1, CheckNeverPaid: 1, CheckTwoOpen: 1, CheckDeadOpen: 2, CheckPrice: 2}

// CheckCodes lists them in the order of the documentation.
var CheckCodes = []string{CheckPaidOff, CheckNoInvoice, CheckUnpaid, CheckNeverPaid, CheckTwice, CheckTwoOpen, CheckDeadOpen, CheckPrice}

const (
	graceDays     = 7    // after a deadline, before anything is said
	unpaidDays    = 15   // an invoice this late should have stopped the service
	neverPaidDays = 35   // a first month, and a few days to pay
	twiceDays     = 3    // two payments this close look like one too many
	twiceWindow   = 365  // days looked at for them
	priceGap      = 0.10 // tolerated between the price paid and the offer
)

// Mismatch is one thing to look at.
type Mismatch struct {
	Code      string `json:"code"`
	Service   string `json:"service"` // core.SourceRef
	Name      string `json:"name"`
	Customer  string `json:"customer"`
	Reference string `json:"reference,omitempty"` // of the invoice or invoices
	Amount    Cents  `json:"amount"`              // at stake; 0: unknown
	Expected  Cents  `json:"expected,omitempty"`  // F08: price of the offer, per month
	Offer     string `json:"offer,omitempty"`     // F08
	Date      Date   `json:"date,omitempty"`      // deadline, payment or start
	Days      int    `json:"days,omitempty"`      // since Date
}

// CheckReport holds the mismatches, the most pressing first.
type CheckReport struct {
	Found []Mismatch `json:"found"`
	// Unread: sources left out, because their services or their unpaid
	// invoices could not be read. Nothing is said about them.
	Unread []string `json:"unread"`
}

// CheckBilling compares the subscriptions with the invoices and the ledger.
func CheckBilling(inv *core.Inventory, subs []Subscription, entries []Entry, recv []Receivables, s *Settings, today Date, loc *time.Location) CheckReport {
	rep := CheckReport{Found: []Mismatch{}, Unread: []string{}}
	if inv == nil {
		return rep
	}
	services := map[string]bool{} // sources whose services are known
	for _, src := range inv.Sources {
		if src.Kind == core.KindBilling {
			services[src.System+":"+src.Name] = src.OK
		}
	}
	invoices := map[string]bool{} // sources whose unpaid invoices are known
	for _, r := range recv {
		for _, src := range inv.Sources {
			if r.Of(src.System, src.Name) {
				invoices[src.System+":"+src.Name] = r.Error == "" && !r.ReadAt.IsZero()
			}
		}
	}
	for src, ok := range services {
		if !ok || !invoices[src] {
			rep.Unread = append(rep.Unread, src)
		}
	}
	slices.Sort(rep.Unread)

	receipts := keptReceipts(entries, today)
	opened := map[string]Date{}    // source -> first receipt in the book
	paid := map[string][]Entry{}   // service -> its receipts
	loose := map[string][]string{} // source -> payers of receipts naming no service
	for _, e := range receipts {
		if opened[e.Source].IsZero() {
			opened[e.Source] = e.Date
		}
		for _, sv := range e.Services {
			paid[sv] = append(paid[sv], e)
		}
		if len(e.Services) == 0 {
			loose[e.Source] = append(loose[e.Source], strings.ToLower(e.Party))
		}
	}
	open := map[string][]OpenInvoice{}
	for _, i := range openInvoices(recv, entries) {
		for _, sv := range i.Services {
			open[sv] = append(open[sv], i)
		}
	}
	abroad := map[string]bool{} // services invoiced in another currency
	for _, r := range recv {
		for _, i := range r.Invoices {
			for _, sv := range i.Services {
				abroad[sv] = abroad[sv] || foreign(i.Currency)
			}
		}
	}
	started, emails := map[string]Date{}, map[string]string{}
	for _, sv := range inv.Services {
		if !sv.CreatedAt.IsZero() {
			started[sv.Ref.String()] = DayIn(sv.CreatedAt, loc)
		}
		emails[sv.Ref.String()] = strings.ToLower(sv.CustomerEmail)
	}
	prices := s.offerPrices(today)

	for _, sub := range subs {
		src := sourceOf(sub.Service)
		if !services[src] {
			continue // failed, or typed by hand: there is no billing to check
		}
		at := func(code string, amount Cents, on Date, ref string) {
			m := Mismatch{Code: code, Service: sub.Service, Name: sub.Name, Customer: sub.Customer, Amount: amount, Date: on, Reference: ref}
			if !on.IsZero() {
				m.Days = max(0, daysBetween(on, today))
			}
			if code == CheckPrice {
				m.Offer, m.Expected = sub.Offer, prices[sub.Offer]
			}
			rep.Found = append(rep.Found, m)
		}
		isActive := sub.Status == core.StatusActive
		stopped := sub.Status == core.StatusCancelled || sub.Status == core.StatusExpired
		late := !sub.Due.IsZero() && daysBetween(sub.Due, today) > graceDays
		list, bills := paid[sub.Service], open[sub.Service]

		if sub.Status == core.StatusSuspended && !sub.LastPaid.IsZero() && sub.Due.After(today.Time) && len(bills) == 0 {
			at(CheckPaidOff, sub.Amount, sub.LastPaid, list[len(list)-1].Reference)
		}
		if a, b, ok := paidTwice(list, sub, today); ok {
			at(CheckTwice, b.Amount, b.Date, a.Reference+", "+b.Reference)
		}
		if isActive && sub.Basis == BasisPaid && !sub.Guessed {
			if want, got := prices[sub.Offer], sub.Monthly(); want > 0 && math.Abs(float64(got-want)) > priceGap*float64(want) {
				at(CheckPrice, got, sub.LastPaid, "")
			}
		}
		if !invoices[src] || abroad[sub.Service] {
			continue
		}
		switch {
		case isActive && late && len(bills) == 0 && !sub.LastPaid.After(sub.Due.Time):
			at(CheckNoInvoice, sub.Amount, sub.Due, "")
		case isActive && len(list) == 0 && len(bills) == 0:
			on := started[sub.Service]
			// Before the book began, or for a payer whose receipts name no
			// service, nobody can tell.
			known := !on.IsZero() && !opened[src].IsZero() && !on.Before(opened[src].Time)
			named := !slices.ContainsFunc(loose[src], func(party string) bool {
				who := strings.ToLower(sub.Customer) // some billing systems only give the name
				return emails[sub.Service] == "" || strings.Contains(party, emails[sub.Service]) || who != "" && strings.Contains(party, who)
			})
			if known && named && daysBetween(on, today) > neverPaidDays {
				at(CheckNeverPaid, sub.Amount, on, "")
			}
		}
		for n, i := range bills {
			if isActive && !i.Due.IsZero() && daysBetween(i.Due, today) > unpaidDays {
				at(CheckUnpaid, i.Amount, i.Due, i.Reference)
			}
			if stopped {
				at(CheckDeadOpen, i.Amount, i.Due, i.Reference)
			}
			if n > 0 && !stopped && !i.Due.IsZero() && slices.ContainsFunc(bills[:n], func(o OpenInvoice) bool { return o.Due == i.Due && o.Amount == i.Amount }) {
				at(CheckTwoOpen, i.Amount, i.Due, i.Reference)
			}
		}
	}
	slices.SortStableFunc(rep.Found, func(a, b Mismatch) int {
		return cmp.Or(cmp.Compare(CheckSeverity[a.Code], CheckSeverity[b.Code]), cmp.Compare(a.Code, b.Code), cmp.Compare(b.Amount, a.Amount), cmp.Compare(a.Service, b.Service))
	})
	return rep
}

// sourceOf cuts "clientxcms:main:12" to "clientxcms:main".
func sourceOf(ref string) string {
	parts := strings.SplitN(ref, ":", 3)
	return strings.Join(parts[:min(2, len(parts))], ":")
}

// paidTwice finds the latest two equal payments of a service a few days
// apart. Someone may pay two periods at once: the deadline then moved by
// both, and nothing is wrong.
func paidTwice(list []Entry, sub Subscription, today Date) (a, b Entry, found bool) {
	usual := 0 // months between two other payments
	for i := 1; i < len(list); i++ {
		p, q := list[i-1], list[i]
		gap := daysBetween(p.Date, q.Date)
		if gap > twiceDays {
			usual = max(1, monthsBetween(p.Date, q.Date))
			continue
		}
		if p.Amount == q.Amount && p.Source == q.Source && p.ExternalID != q.ExternalID && strings.Contains(p.Source, ":") && daysBetween(q.Date, today) <= twiceWindow {
			a, b, found = p, q, true
		}
	}
	if found && usual > 0 && b.Date == sub.LastPaid && monthsBetween(b.Date, sub.Due) >= 2*usual {
		return a, b, false
	}
	return a, b, found
}
