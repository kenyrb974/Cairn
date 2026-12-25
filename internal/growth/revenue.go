package growth

import (
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/finance"
)

// Revenue is what customers paid in a month, refunds deducted. It is money
// received, on the day it was: a yearly payment counts in one month.
type Revenue struct {
	Month   time.Time     // first day, UTC
	Renewal finance.Cents // services that were already running
	First   finance.Cents // first payment of a service
	Other   finance.Cents // no service named, or impossible to tell
}

func (r Revenue) Total() finance.Cents { return r.Renewal + r.First + r.Other }

type class int

const (
	other class = iota
	firstPay
	renewal
)

// Revenues splits the receipts by month. started gives when each service
// began (core.SourceRef string), when it is known.
func Revenues(entries []finance.Entry, started map[string]time.Time) map[time.Time]Revenue {
	var receipts []finance.Entry
	cancelled := map[int64]bool{}
	opened := map[string]time.Time{} // source -> first receipt in the book
	for _, e := range entries {
		if e.Kind != finance.Receipt {
			continue
		}
		receipts = append(receipts, e)
		if e.Cancels != 0 {
			cancelled[e.Cancels] = true
		}
		opened[e.Source] = earliest(opened[e.Source], e.Date.Time)
	}
	// The book is in the order of writing: an import may bring old payments.
	slices.SortStableFunc(receipts, func(a, b finance.Entry) int { return a.Date.Compare(b.Date.Time) })

	paid := map[string]bool{}
	bySeq := map[int64]class{}
	byInvoice := map[string]class{}
	var later []finance.Entry // they follow the payment they undo
	out := map[time.Time]Revenue{}
	add := func(e finance.Entry, c class) {
		m := time.Date(e.Date.Year(), e.Date.Month(), 1, 0, 0, 0, 0, time.UTC)
		r := out[m]
		r.Month = m
		switch c {
		case renewal:
			r.Renewal += e.Amount
		case firstPay:
			r.First += e.Amount
		default:
			r.Other += e.Amount
		}
		out[m] = r
	}
	for _, e := range receipts {
		if e.Cancels != 0 || e.Amount < 0 {
			later = append(later, e)
			continue
		}
		c := classify(e, paid, started, opened[e.Source])
		bySeq[e.Seq] = c
		byInvoice[e.Source+" "+e.ExternalID] = c
		if !cancelled[e.Seq] {
			for _, s := range e.Services {
				paid[s] = true
			}
		}
		add(e, c)
	}
	paidBy := func(e finance.Entry) class { // unknown receipt: other
		if c, ok := bySeq[e.Refunds]; ok {
			return c
		}
		return byInvoice[invoiceOf(e)]
	}
	for _, e := range later {
		if e.Cancels != 0 {
			c, ok := bySeq[e.Cancels]
			if !ok { // the cancellation of a refund
				i := slices.IndexFunc(later, func(x finance.Entry) bool { return x.Seq == e.Cancels })
				if i >= 0 {
					c = paidBy(later[i])
				}
			}
			add(e, c)
			continue
		}
		add(e, paidBy(e))
	}
	return out
}

// invoiceOf finds the invoice a refund gives back (see the billing adapters).
func invoiceOf(e finance.Entry) string {
	return e.Source + " " + strings.TrimSuffix(e.ExternalID, "-refund")
}

func classify(e finance.Entry, paid map[string]bool, started map[string]time.Time, opened time.Time) class {
	result := other
	for i, s := range e.Services {
		c := firstPay
		start, known := started[s]
		switch {
		case paid[s]:
			c = renewal
		case known && !start.IsZero():
			// It ran before the book began: earlier payments are missing. A
			// few days apart, it is only the time taken to pay.
			if start.AddDate(0, 0, 7).Before(opened) {
				c = renewal
			}
		case e.Date.Year() == opened.Year() && e.Date.Month() == opened.Month():
			c = other // the book begins there: nobody knows what came before
		}
		if i > 0 && c != result {
			return other // one amount for both: do not split it
		}
		result = c
	}
	return result
}
