package finance

import (
	"slices"
	"strings"
	"time"
)

type InvoiceState string

const (
	InvoiceLate     InvoiceState = "late"
	InvoiceOpen     InvoiceState = "open"
	InvoicePaid     InvoiceState = "paid"
	InvoicePart     InvoiceState = "part_refunded"
	InvoiceRefunded InvoiceState = "refunded"
)

// Invoice is an invoice of a billing system, as Cairn knows it: paid ones
// come from the ledger, the others from the last reading. Cairn issues none.
type Invoice struct {
	Source    string       `json:"source"`
	Reference string       `json:"reference"`
	Party     string       `json:"party"`
	State     InvoiceState `json:"state"`
	Date      Date         `json:"date"`   // day of payment, or date limit; zero: unknown
	Amount    Cents        `json:"amount"` // paid, or left to pay
	Refunded  Cents        `json:"refunded"`
	DaysLate  int          `json:"days_late"`
	Method    string       `json:"method,omitempty"`
	Seq       int64        `json:"seq,omitempty"` // receipt in the ledger
}

// Owed: not paid yet.
func (i Invoice) Owed() bool { return i.State == InvoiceLate || i.State == InvoiceOpen }

// BuildInvoices lists the invoices, those to be paid first (the latest
// payers on top), then the paid ones, most recent first.
func BuildInvoices(entries []Entry, recv []Receivables, today Date) []Invoice {
	given := RefundsBySeq(entries)
	known := map[[2]string]bool{}
	for _, e := range entries { // cancelled ones too: they were paid
		if e.Kind == Receipt && e.ExternalID != "" {
			known[[2]string{e.Source, e.ExternalID}] = true
		}
	}
	var out []Invoice
	for _, r := range recv {
		for _, o := range r.Invoices {
			if o.Amount <= 0 || foreign(o.Currency) || known[[2]string{o.Source, o.ExternalID}] {
				continue
			}
			i := Invoice{Source: o.Source, Reference: o.Reference, Party: o.Party, State: InvoiceOpen, Date: o.Due, Amount: o.Amount}
			if !o.Due.IsZero() {
				if i.DaysLate = max(0, daysBetween(o.Due, today)); i.DaysLate > 0 {
					i.State = InvoiceLate
				}
			}
			out = append(out, i)
		}
	}
	for _, e := range LiveEntries(entries) {
		// A billing system is named "type:name"; "manual" and "bank" are not.
		if e.Kind != Receipt || e.Amount <= 0 || e.ExternalID == "" || !strings.Contains(e.Source, ":") {
			continue
		}
		i := Invoice{Source: e.Source, Reference: e.Reference, Party: e.Party, State: InvoicePaid, Date: e.Date, Amount: e.Amount,
			Refunded: given[e.Seq].Amount, Method: e.Method, Seq: e.Seq}
		switch {
		case i.Refunded >= i.Amount:
			i.State = InvoiceRefunded
		case i.Refunded > 0:
			i.State = InvoicePart
		}
		out = append(out, i)
	}
	slices.SortStableFunc(out, func(a, b Invoice) int {
		if a.Owed() != b.Owed() {
			if a.Owed() {
				return -1
			}
			return 1
		}
		if a.Owed() {
			return b.DaysLate - a.DaysLate
		}
		return b.Date.Compare(a.Date.Time)
	})
	return out
}

// InvoiceTotals sums up a list of invoices.
type InvoiceTotals struct {
	Owed, Late, PaidMonth, RefundedYear Cents
	OwedCount, LateCount, PaidCount     int
}

// TotalInvoices counts the payments of the month of today, and the refunds
// written in the ledger during its year.
func TotalInvoices(list []Invoice, entries []Entry, today Date) InvoiceTotals {
	var t InvoiceTotals
	month := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	for _, i := range list {
		switch {
		case i.Owed():
			t.Owed += i.Amount
			t.OwedCount++
			if i.State == InvoiceLate {
				t.Late += i.Amount
				t.LateCount++
			}
		case !i.Date.Before(month) && !i.Date.After(today.Time):
			t.PaidMonth += i.Amount
			t.PaidCount++
		}
	}
	for _, e := range LiveEntries(entries) {
		if e.Kind == Receipt && e.Amount < 0 && e.Date.Year() == today.Year() {
			t.RefundedYear -= e.Amount
		}
	}
	return t
}
