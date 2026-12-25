package finance

import (
	"context"
	"errors"
	"strings"
)

// Refund is money given back on one receipt, in part or in full. It becomes
// a negative receipt tied to it by Entry.Refunds.
type Refund struct {
	Amount    Cents // positive
	Date      Date
	Method    string // "": the same as the receipt
	Reference string // "": made from the reference of the receipt
	Account   string
	Note      string
	Bank      string // BankTx.Key it was written from
	// Known is how many refunds of this receipt the person saw. When there
	// are more, the form was sent twice or someone else wrote one meanwhile.
	Known int
}

var (
	ErrNotFound       = errors.New("entry not found")
	ErrNotRefundable  = errors.New("only a receipt that is neither a refund nor cancelled can be refunded")
	ErrRefundTooBig   = errors.New("the refund is larger than what is left of the receipt")
	ErrRefundTooEarly = errors.New("a refund cannot be dated before the payment")
	ErrRefundStale    = errors.New("another refund of this receipt was recorded meanwhile")
	// ErrHasRefunds: cancelling the receipt would give the money back twice.
	ErrHasRefunds = errors.New("this receipt has refunds: cancel them first")
)

// The billing adapters name the full refund of invoice 12 "12-refund".
const refundSuffix = "-refund"

// Refunds sums what was given back on each receipt.
type Refunds struct {
	Amount Cents // positive
	Count  int
}

// RefundsBySeq gives the refunds of each receipt, by its number. Cancelled
// refunds count for nothing.
func RefundsBySeq(entries []Entry) map[int64]Refunds {
	live := LiveEntries(entries)
	invoice := map[[2]string]int64{}
	for _, e := range live {
		if e.Kind == Receipt && e.Amount > 0 && e.ExternalID != "" {
			invoice[[2]string{e.Source, e.ExternalID}] = e.Seq
		}
	}
	out := map[int64]Refunds{}
	for _, e := range live {
		seq := e.Refunds
		// Imports made before the field existed only have the invoice number.
		if id, ok := strings.CutSuffix(e.ExternalID, refundSuffix); seq == 0 && ok && e.Kind == Receipt && e.Amount < 0 {
			seq = invoice[[2]string{e.Source, id}]
		}
		if seq != 0 {
			r := out[seq]
			r.Amount -= e.Amount
			r.Count++
			out[seq] = r
		}
	}
	return out
}

// Refundable tells if a refund can be written on e, given its refunds.
func (e Entry) Refundable(given Refunds) bool {
	return e.Kind == Receipt && e.Cancels == 0 && e.Refunds == 0 && e.Amount > given.Amount
}

// Refund writes a refund of the receipt seq. Like Cancel, it follows the
// very book that was checked.
func (l *Ledger) Refund(ctx context.Context, seq int64, r Refund) (Entry, error) {
	if l.Actor == "" {
		return Entry{}, errors.New("actor required")
	}
	if r.Amount <= 0 || r.Date.IsZero() {
		return Entry{}, errors.New("a refund needs a date and a positive amount")
	}
	for range maxAttempts {
		e, err := l.refundOnce(ctx, seq, r)
		if !errors.Is(err, ErrSeqTaken) {
			return e, err
		}
	}
	return Entry{}, errBusy
}

func (l *Ledger) refundOnce(ctx context.Context, seq int64, r Refund) (Entry, error) {
	all, err := l.Store.Entries(ctx, EntryFilter{})
	if err != nil {
		return Entry{}, err
	}
	var orig *Entry
	for i := range all {
		if all[i].Seq == seq {
			orig = &all[i]
		}
		if all[i].Cancels == seq {
			return Entry{}, ErrNotRefundable
		}
	}
	if orig == nil {
		return Entry{}, ErrNotFound
	}
	given := RefundsBySeq(all)[seq]
	switch {
	case orig.Kind != Receipt || orig.Amount <= 0 || orig.Cancels != 0 || orig.Refunds != 0:
		return Entry{}, ErrNotRefundable
	case given.Count != r.Known:
		return Entry{}, ErrRefundStale
	case r.Amount > orig.Amount-given.Amount:
		return Entry{}, ErrRefundTooBig
	case r.Date.Before(orig.Date.Time):
		return Entry{}, ErrRefundTooEarly
	}
	e := Entry{Kind: Receipt, Date: r.Date, Amount: -r.Amount, Party: orig.Party, Method: r.Method, Reference: r.Reference,
		Source: orig.Source, Category: orig.Category, Node: orig.Node, Products: orig.Products, Services: orig.Services,
		Note: r.Note, Account: r.Account, Bank: r.Bank, Refunds: seq}
	if e.Method == "" {
		e.Method = orig.Method
	}
	if e.Reference == "" {
		e.Reference = "Remboursement " + orig.Reference
	}
	return l.insertAfter(ctx, &all[len(all)-1], e)
}

// settleRefund prepares the full refund of an invoice read from a billing
// system: what was already given back in part must not leave the book twice.
// It returns the number of the receipt (0: unknown) and what is left.
func settleRefund(p Payment, book []Entry) (int64, Cents) {
	id, ok := strings.CutSuffix(p.ExternalID, refundSuffix)
	if !ok || p.Amount >= 0 {
		return 0, p.Amount
	}
	for _, e := range LiveEntries(book) {
		if e.Kind == Receipt && e.Source == p.Source && e.ExternalID == id {
			return e.Seq, min(0, p.Amount+RefundsBySeq(book)[e.Seq].Amount)
		}
	}
	return 0, p.Amount
}
