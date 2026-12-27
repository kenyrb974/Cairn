package finance

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Repeat values of a Bill, and frequencies of the URSSAF declaration.
const (
	Monthly   = "monthly"
	Quarterly = "quarterly"
	Yearly    = "yearly"
)

var repeatMonths = map[string]int{Monthly: 1, Quarterly: 3, Yearly: 12}

// Bill is something to pay, or to be paid when Kind is Receipt (an invoice
// sent outside the billing system). A repeating bill stands for all its
// deadlines. Bills hold no payment: payments are ledger entries carrying
// the deadline's key, so cancelling an entry reopens the deadline.
type Bill struct {
	ID        string    `json:"id" bson:"id"`
	Kind      Kind      `json:"kind" bson:"kind"` // the entry a payment writes
	Party     string    `json:"party" bson:"party"`
	Label     string    `json:"label,omitempty" bson:"label,omitempty"`
	Amount    Cents     `json:"amount" bson:"amount"`
	Due       Date      `json:"due" bson:"due"` // first deadline when repeating
	Repeat    string    `json:"repeat,omitempty" bson:"repeat,omitempty"`
	Method    string    `json:"method,omitempty" bson:"method,omitempty"` // how it is meant to be paid
	Account   string    `json:"account,omitempty" bson:"account,omitempty"`
	Reference string    `json:"reference,omitempty" bson:"reference,omitempty"`
	Category  string    `json:"category,omitempty" bson:"category,omitempty"`
	Node      string    `json:"node,omitempty" bson:"node,omitempty"`
	Planned   string    `json:"planned,omitempty" bson:"planned,omitempty"` // see Entry.Planned
	CreatedAt time.Time `json:"created_at" bson:"created_at"`
	CreatedBy string    `json:"created_by" bson:"created_by"`
	// ClosedOn drops the unpaid bill, or the deadlines after that day.
	ClosedOn *Date `json:"closed_on,omitempty" bson:"closed_on,omitempty"`
}

func (b Bill) Validate() error {
	switch {
	case b.Kind != Receipt && b.Kind != Purchase && b.Kind != Levy:
		return fmt.Errorf("invalid kind %q", b.Kind)
	case strings.TrimSpace(b.Party) == "":
		return errors.New("party required")
	case b.Amount <= 0:
		return errors.New("a positive amount is required")
	case b.Due.IsZero():
		return errors.New("due date required")
	case b.Repeat != "" && repeatMonths[b.Repeat] == 0:
		return fmt.Errorf("invalid repeat %q", b.Repeat)
	}
	return nil
}

// Skip marks one deadline as needing no payment (nothing owed, or settled
// before Cairn followed it).
type Skip struct {
	Key    string    `json:"key" bson:"key"`
	Reason string    `json:"reason" bson:"reason"`
	At     time.Time `json:"at" bson:"at"`
	By     string    `json:"by" bson:"by"`
}

// ErrBillNotFound: unknown id, or the bill is closed already.
var ErrBillNotFound = errors.New("bill not found")

// BillStore persists bills, skipped deadlines and customers' unpaid invoices.
type BillStore interface {
	InsertBill(ctx context.Context, b Bill) error
	Bills(ctx context.Context) ([]Bill, error)
	CloseBill(ctx context.Context, id string, on Date) error
	SaveSkip(ctx context.Context, s Skip) error
	DeleteSkip(ctx context.Context, key string) error
	Skips(ctx context.Context) ([]Skip, error)
	SaveReceivables(ctx context.Context, r Receivables) error // replaces the source's
	DeleteReceivables(ctx context.Context, source string) error
	Receivables(ctx context.Context) ([]Receivables, error)
}

type DueState string

const (
	DueOpen    DueState = "open"
	DuePartial DueState = "partial"
	DuePaid    DueState = "paid"
	DueSkipped DueState = "skipped"
)

// Origins of the deadlines Cairn computes itself.
const (
	OriginURSSAF = "urssaf"
	OriginCFE    = "cfe"
)

// Due is one deadline, with what the ledger says was paid.
type Due struct {
	Key       string   `json:"key"`
	BillID    string   `json:"bill_id,omitempty"`
	Origin    string   `json:"origin,omitempty"` // urssaf, cfe; empty for a bill
	Kind      Kind     `json:"kind"`
	Party     string   `json:"party"`
	Label     string   `json:"label,omitempty"`
	Repeat    string   `json:"repeat,omitempty"`
	Date      Date     `json:"date"`
	Days      int      `json:"days"`                // until the deadline; negative when past
	Amount    Cents    `json:"amount"`              // expected
	Estimated bool     `json:"estimated,omitempty"` // computed by Cairn, the notice decides
	Unknown   bool     `json:"unknown,omitempty"`   // no amount could be computed
	Running   bool     `json:"running,omitempty"`   // the period is not over: nothing to pay yet
	Paid      Cents    `json:"paid"`
	Remaining Cents    `json:"remaining"`
	State     DueState `json:"state"`
	PaidOn    Date     `json:"paid_on,omitempty"`
	Method    string   `json:"method,omitempty"`  // used, or meant to be used while open
	Account   string   `json:"account,omitempty"` // same
	Reason    string   `json:"reason,omitempty"`  // why it was skipped
	Reference string   `json:"reference,omitempty"`
	Category  string   `json:"category,omitempty"`
	Node      string   `json:"node,omitempty"`
	Planned   string   `json:"planned,omitempty"`
	Entries   int      `json:"entries"` // ledger entries about it, cancellations included

	// URSSAF only: what to declare, and the rates of the months it covers.
	Turnover Cents     `json:"turnover,omitempty"`
	Rates    []float64 `json:"rates,omitempty"`
}

// Open: something is still expected.
func (d Due) Open() bool { return d.State == DueOpen || d.State == DuePartial }

// Late: open and the deadline has passed.
func (d Due) Late() bool { return d.Open() && d.Days < 0 }

// duesHorizon is how far repeating bills are unrolled.
const duesHorizon = 60

// BuildDues lists every deadline up to the horizon (and at least the next
// one of each repeating bill), oldest first. s may be nil.
func BuildDues(bills []Bill, skips []Skip, s *Settings, entries []Entry, today Date) []Due {
	return buildDues(bills, skips, s, entries, today, today.AddDate(0, 0, duesHorizon), today)
}

// buildDues unrolls the bills up to horizon, and the official periods up to
// the one of the day official.
func buildDues(bills []Bill, skips []Skip, s *Settings, entries []Entry, today Date, horizon time.Time, official Date) []Due {
	var out []Due
	for _, b := range bills {
		d := Due{BillID: b.ID, Kind: b.Kind, Party: b.Party, Label: b.Label, Repeat: b.Repeat, Amount: b.Amount, Method: b.Method, Account: b.Account,
			Reference: b.Reference, Category: b.Category, Node: b.Node, Planned: b.Planned}
		step := repeatMonths[b.Repeat]
		if step == 0 {
			d.Key, d.Date = b.ID, b.Due
			out = append(out, d)
			continue
		}
		for i := 0; ; i++ {
			on := addMonths(b.Due, i*step)
			if b.ClosedOn != nil && on.After(b.ClosedOn.Time) {
				break
			}
			d.Key, d.Date = b.ID+"@"+on.Format("2006-01-02"), on
			out = append(out, d)
			if on.After(horizon) || !on.Before(today.Time) && addMonths(b.Due, (i+1)*step).After(horizon) {
				break
			}
		}
	}
	if s != nil && s.Dues != nil {
		out = append(out, officialDues(s, entries, today, official)...)
	}

	byBill := map[string][]Entry{}
	cancelled := map[int64]bool{}
	for _, e := range entries {
		if e.Bill != "" {
			byBill[e.Bill] = append(byBill[e.Bill], e)
			cancelled[e.Cancels] = true
		}
	}
	skipped := map[string]Skip{}
	for _, k := range skips {
		skipped[k.Key] = k
	}
	closed := map[string]bool{}
	for _, b := range bills {
		closed[b.ID] = b.ClosedOn != nil && b.Repeat == ""
	}
	kept := out[:0]
	for _, d := range out {
		settled := false
		d.State = DueOpen
		for _, e := range byBill[d.Key] {
			d.Entries++
			d.Paid += e.Amount
			if e.Cancels == 0 && !cancelled[e.Seq] {
				settled = settled || e.Settles
				d.PaidOn, d.Method, d.Account = e.Date, e.Method, e.Account
			}
		}
		switch {
		case settled || d.Paid > 0 && !d.Estimated && d.Paid >= d.Amount:
			d.State = DuePaid
		case d.Paid > 0:
			d.State = DuePartial
		}
		if k, ok := skipped[d.Key]; ok && d.State != DuePaid {
			d.State, d.Reason = DueSkipped, k.Reason
		}
		if d.State == DuePaid {
			d.Running = false
		}
		if d.Open() {
			if closed[d.BillID] && d.State == DueOpen {
				continue // a bill entered by mistake
			}
			d.Remaining = max(0, d.Amount-d.Paid)
			d.Days = daysBetween(today, d.Date)
		}
		kept = append(kept, d)
	}
	sort.SliceStable(kept, func(i, j int) bool { return kept[i].Date.Before(kept[j].Date.Time) })
	return kept
}

// officialDues computes the URSSAF deadlines (last day of the month after
// the period) and the CFE one (15 December). A deadline on a weekend is not
// moved: sources disagree on whether URSSAF accepts the next working day.
func officialDues(s *Settings, entries []Entry, today, until Date) []Due {
	c := s.Dues
	var out []Due
	since := monthOf(maxTime(c.Since.Time, s.CreationDate.Time))
	if step := repeatMonths[c.Contributions]; step > 0 {
		for _, p := range contributionPeriods(s.CreationDate, step, until) {
			if !p.last.After(since) && !p.last.Equal(since) {
				continue
			}
			d := Due{Key: "urssaf@" + p.last.Format("2006-01"), Origin: OriginURSSAF, Kind: Levy, Party: "URSSAF", Label: p.label(step),
				Date: Date{p.last.AddDate(0, 2, -1)}, Estimated: true, Running: !today.After(p.last.AddDate(0, 1, -1)),
				Method: c.Method, Account: c.Account, Category: "cotisations"}
			// Rounded month by month, like the report.
			for m := p.first; !m.After(p.last); m = m.AddDate(0, 1, 0) {
				var ca Cents
				for _, e := range entries {
					if e.Kind == Receipt && monthOf(e.Date.Time).Equal(m) {
						ca += e.Amount
					}
				}
				rate := s.Rate(m)
				d.Amount += ca.MulPct(rate)
				d.Turnover += ca
				if len(d.Rates) == 0 || d.Rates[len(d.Rates)-1] != rate {
					d.Rates = append(d.Rates, rate)
				}
			}
			d.Amount, d.Turnover = max(0, d.Amount), max(0, d.Turnover)
			out = append(out, d)
		}
	}
	if c.CFE {
		yearly := yearlyTurnover(entries)
		for y := since.Year(); y <= until.Year(); y++ {
			on := Date{time.Date(y, 12, 15, 0, 0, 0, 0, time.UTC)}
			if on.Before(since) {
				continue
			}
			amount, note := CFEAnnual(s, y, yearly)
			unknown := strings.HasPrefix(note, cfeUnknown)
			if amount == 0 && !unknown {
				continue // exempt
			}
			out = append(out, Due{Key: fmt.Sprintf("cfe@%d", y), Origin: OriginCFE, Kind: Levy, Party: "Impôts (DGFiP)", Label: fmt.Sprintf("CFE %d", y),
				Date: on, Amount: amount, Estimated: true, Unknown: unknown, Method: c.Method, Account: c.Account, Category: "impôts"})
		}
	}
	return out
}

type period struct{ first, last time.Time } // first days of months

func (p period) label(step int) string {
	n := (p.last.Year()-p.first.Year())*12 + int(p.last.Month()-p.first.Month()) + 1
	switch {
	case n != step:
		return fmt.Sprintf("Cotisations de %s à %s", p.first.Format("01/2006"), p.last.Format("01/2006"))
	case step == 3:
		return fmt.Sprintf("Cotisations T%d %d", (int(p.last.Month())+2)/3, p.last.Year())
	}
	return "Cotisations de " + p.last.Format("01/2006")
}

// contributionPeriods lists the declared periods, up to the running one.
// The first declaration of a new business also covers the next quarter, or
// the next three months (justice.fr, checked 2026-12-24).
func contributionPeriods(created Date, step int, today Date) []period {
	first := monthOf(created.Time)
	last := first.AddDate(0, 3, 0)
	if step == 3 {
		q := first.AddDate(0, -(int(first.Month())-1)%3, 0) // start of the quarter
		last = q.AddDate(0, 5, 0)
	}
	var out []period
	for !first.After(today.Time) {
		out = append(out, period{first, last})
		first = last.AddDate(0, 1, 0)
		last = first.AddDate(0, step-1, 0)
	}
	return out
}

// addMonths keeps the day, or the last one of a shorter month.
func addMonths(d Date, n int) Date {
	first := monthOf(d.Time).AddDate(0, n, 0)
	end := first.AddDate(0, 1, -1).Day()
	return Date{first.AddDate(0, 0, min(d.Day(), end)-1)}
}

func daysBetween(a, b Date) int { return int(b.Sub(a.Time).Hours() / 24) }

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// Payment recorded against a deadline.
type DuePayment struct {
	Date      Date
	Amount    Cents
	Method    string
	Account   string
	Reference string
	Note      string
	Bank      string // BankTx.Key, when written from a statement
	Settles   bool   // nothing left to pay even if the amount differs
	Seen      int    // Due.Entries when the form was shown: a replay is refused
}

// PayDue writes the payment of d to the ledger. The same form sent twice
// gives ErrDuplicate.
func (l *Ledger) PayDue(ctx context.Context, d Due, p DuePayment) (Entry, error) {
	if p.Amount <= 0 {
		return Entry{}, errors.New("a positive amount is required")
	}
	ref := strings.TrimSpace(p.Reference)
	if ref == "" {
		ref = strings.TrimSpace(d.Reference)
	}
	if ref == "" {
		ref = strings.TrimSpace(d.Label)
	}
	if ref == "" {
		ref = d.Date.Format("2006-01-02")
	}
	return l.Append(ctx, Entry{Kind: d.Kind, Date: p.Date, Amount: p.Amount, Party: d.Party, Method: p.Method, Reference: ref,
		Source: "bill", ExternalID: fmt.Sprintf("%s#%d", d.Key, p.Seen), Category: d.Category, Node: d.Node, Note: p.Note,
		Account: p.Account, Bill: d.Key, Bank: p.Bank, Settles: p.Settles, Planned: d.Planned})
}
