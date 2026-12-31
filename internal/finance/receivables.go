package finance

import (
	"context"
	"slices"
	"sort"
	"time"
)

// OpenInvoice is an invoice of the billing system that is not paid yet.
type OpenInvoice struct {
	Source     string   `json:"source" bson:"source"`
	ExternalID string   `json:"external_id" bson:"external_id"` // same as Payment.ExternalID once paid
	Party      string   `json:"party" bson:"party"`
	Reference  string   `json:"reference" bson:"reference"`
	Amount     Cents    `json:"amount" bson:"amount"`                         // left to pay
	Currency   string   `json:"currency,omitempty" bson:"currency,omitempty"` // empty: euro. Another one is not summed.
	Due        Date     `json:"due" bson:"due"`                               // zero when the source gives none
	Services   []string `json:"services,omitempty" bson:"services,omitempty"`
}

// UnpaidSource is implemented by billing adapters that list unpaid invoices.
type UnpaidSource interface {
	Name() string
	Unpaid(ctx context.Context, loc *time.Location) ([]OpenInvoice, error)
}

// Receivables is the last reading of one source. A failed reading keeps the
// invoices of the previous one, with the error.
type Receivables struct {
	Source   string        `json:"source" bson:"source"`
	ReadAt   time.Time     `json:"read_at" bson:"read_at"` // last successful reading
	Invoices []OpenInvoice `json:"invoices" bson:"invoices"`
	Error    string        `json:"error,omitempty" bson:"error,omitempty"`
}

// Of tells if this is the reading of a source: it is kept under the name of
// its adapter, "main", while references say "clientxcms:main".
func (r Receivables) Of(system, name string) bool {
	return r.Source == name || r.Source == system+":"+name
}

// SyncUnpaid reads the unpaid invoices of each source that has them, and
// returns the errors by source name.
func SyncUnpaid(ctx context.Context, st BillStore, sources []PaymentSource, now time.Time, loc *time.Location) map[string]error {
	errs := map[string]error{}
	before := map[string]Receivables{}
	if list, err := st.Receivables(ctx); err == nil {
		for _, r := range list {
			before[r.Source] = r
		}
	}
	for _, src := range sources {
		us, ok := src.(UnpaidSource)
		if !ok {
			continue
		}
		r := Receivables{Source: src.Name(), ReadAt: now.UTC().Truncate(time.Millisecond)}
		inv, err := us.Unpaid(ctx, loc)
		if err != nil {
			errs[r.Source] = err
			r = before[r.Source]
			r.Source, r.Error = src.Name(), err.Error()
		} else {
			r.Invoices = inv
		}
		if err := st.SaveReceivables(ctx, r); err != nil {
			errs[r.Source] = err
		}
	}
	return errs
}

// ForgetGone drops what was read from a source that is no longer there: its
// invoices would stay to be paid for ever. sources must be all of them.
func ForgetGone(ctx context.Context, st BillStore, sources []PaymentSource) error {
	list, err := st.Receivables(ctx)
	if err != nil {
		return err
	}
	for _, r := range list {
		if !slices.ContainsFunc(sources, func(s PaymentSource) bool { return s.Name() == r.Source }) {
			if err := st.DeleteReceivables(ctx, r.Source); err != nil {
				return err
			}
		}
	}
	return nil
}

// Debt is one expected payment of a customer.
type Debt struct {
	Party     string `json:"party"`
	Reference string `json:"reference"`
	Source    string `json:"source,omitempty"`   // billing system
	DueKey    string `json:"due_key,omitempty"`  // bill entered in Cairn
	Due       Date   `json:"due,omitempty"`      // zero: unknown
	DaysLate  int    `json:"days_late"`          // 0 when not late
	Amount    Cents  `json:"amount"`             // left to pay
	Services  int    `json:"services,omitempty"` // services covered
}

// Debtor groups what one customer owes.
type Debtor struct {
	Party      string `json:"party"`
	Late       Cents  `json:"late"`
	Total      Cents  `json:"total"`
	DaysLate   int    `json:"days_late"` // of the oldest unpaid invoice
	LastMethod string `json:"last_method,omitempty"`
	LastPaid   Date   `json:"last_paid,omitempty"`
	Debts      []Debt `json:"debts"`
}

// BuildDebtors merges the unpaid invoices of the billing systems and the
// receipts expected in Cairn, latest payers first. Invoices already in the
// ledger are left out: they were paid since the last reading.
func BuildDebtors(recv []Receivables, dues []Due, entries []Entry, today Date) []Debtor {
	paid := map[[2]string]bool{}
	last := map[string]Entry{}
	cancelled := map[int64]bool{}
	for _, e := range entries {
		cancelled[e.Cancels] = true
	}
	for _, e := range entries {
		if e.Kind != Receipt {
			continue
		}
		if e.ExternalID != "" {
			paid[[2]string{e.Source, e.ExternalID}] = true
		}
		if e.Cancels == 0 && !cancelled[e.Seq] && e.Amount > 0 && !e.Date.Before(last[e.Party].Date.Time) {
			last[e.Party] = e
		}
	}
	by := map[string]*Debtor{}
	add := func(d Debt) {
		p := by[d.Party]
		if p == nil {
			p = &Debtor{Party: d.Party, LastMethod: last[d.Party].Method, LastPaid: last[d.Party].Date}
			by[d.Party] = p
		}
		if !d.Due.IsZero() {
			d.DaysLate = max(0, daysBetween(d.Due, today))
		}
		if d.DaysLate > 0 {
			p.Late += d.Amount
		}
		p.DaysLate = max(p.DaysLate, d.DaysLate)
		p.Total += d.Amount
		p.Debts = append(p.Debts, d)
	}
	for _, r := range recv {
		for _, i := range r.Invoices {
			if i.Amount > 0 && !foreign(i.Currency) && !paid[[2]string{i.Source, i.ExternalID}] {
				add(Debt{Party: i.Party, Reference: i.Reference, Source: i.Source, Due: i.Due, Amount: i.Amount, Services: len(i.Services)})
			}
		}
	}
	for _, d := range dues {
		if d.Kind == Receipt && d.Open() {
			ref := d.Reference
			if ref == "" {
				ref = d.Label
			}
			add(Debt{Party: d.Party, Reference: ref, DueKey: d.Key, Due: d.Date, Amount: d.Remaining})
		}
	}
	out := make([]Debtor, 0, len(by))
	for _, p := range by {
		sort.SliceStable(p.Debts, func(i, j int) bool { return p.Debts[i].DaysLate > p.Debts[j].DaysLate })
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.DaysLate != b.DaysLate {
			return a.DaysLate > b.DaysLate
		}
		if a.Total != b.Total {
			return a.Total > b.Total
		}
		return a.Party < b.Party
	})
	return out
}

// MethodTotal sums what went through one payment method.
type MethodTotal struct {
	Method   string `json:"method"`
	Account  string `json:"account,omitempty"`
	In       Cents  `json:"in"`
	InCount  int    `json:"in_count"`
	Out      Cents  `json:"out"`
	OutCount int    `json:"out_count"`
}

// ByMethod sums entries per method and account, largest first.
// Cancelled entries count for nothing.
func ByMethod(entries []Entry) []MethodTotal {
	cancelled := map[int64]bool{}
	for _, e := range entries {
		cancelled[e.Cancels] = true
	}
	by := map[[2]string]*MethodTotal{}
	for _, e := range entries {
		if e.Cancels != 0 || cancelled[e.Seq] {
			continue
		}
		k := [2]string{e.Method, e.Account}
		t := by[k]
		if t == nil {
			t = &MethodTotal{Method: e.Method, Account: e.Account}
			by[k] = t
		}
		if e.Kind == Receipt {
			t.In += e.Amount
			t.InCount++
		} else {
			t.Out += e.Amount
			t.OutCount++
		}
	}
	out := make([]MethodTotal, 0, len(by))
	for _, t := range by {
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.In+a.Out != b.In+b.Out {
			return a.In+a.Out > b.In+b.Out
		}
		return a.Method+a.Account < b.Method+b.Account
	})
	return out
}
