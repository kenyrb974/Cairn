package finance

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
)

// BankTx is one line of a bank statement, read from a file the user
// downloaded. Only the ledger counts in the accounts: a line is compared
// with it, or helps to write an entry.
type BankTx struct {
	Key     string `json:"key" bson:"key"`         // same line, same key: importing twice adds nothing
	Import  string `json:"import" bson:"import"`   // import that brought it
	Account string `json:"account" bson:"account"` // name given by the user, e.g. Shine
	Date    Date   `json:"date" bson:"date"`
	Amount  Cents  `json:"amount" bson:"amount"` // negative when money goes out
	Party   string `json:"party" bson:"party"`
	Label   string `json:"label,omitempty" bson:"label,omitempty"`
	Method  string `json:"method,omitempty" bson:"method,omitempty"` // guessed
	Format  string `json:"format" bson:"format"`

	ImportedAt time.Time `json:"imported_at" bson:"imported_at"`
	ImportedBy string    `json:"imported_by" bson:"imported_by"`
	Ignored    string    `json:"ignored,omitempty" bson:"ignored,omitempty"` // why no entry is needed

	// Only used to build Key: the account number is never stored.
	number, ref string
}

var ErrBankTxNotFound = errors.New("bank transaction not found")

// BankStore keeps the lines of the statements.
type BankStore interface {
	SaveBankTxs(ctx context.Context, txs []BankTx) (added int, err error) // known keys are left as they are
	BankTxs(ctx context.Context) ([]BankTx, error)
	IgnoreBankTx(ctx context.Context, key, reason string) error // "" puts it back
	DeleteBankImport(ctx context.Context, id string) (int, error)
}

// BankLine is a transaction with what Cairn knows about it.
type BankLine struct {
	BankTx
	Entry   *Entry       // ledger entry it matches
	Due     *Due         // open deadline it probably pays
	Refund  *Entry       // receipt it probably gives back, in part or in full
	Invoice *OpenInvoice // unpaid invoice of the billing it probably pays
}

// Todo: nothing explains the line yet.
func (l BankLine) Todo() bool { return l.Entry == nil && l.Ignored == "" }

// A card payment reaches the account a few days later.
const bankDays = 5

// signed is the effect of an entry on the bank account.
func (e Entry) signed() Cents {
	if e.Kind == Receipt {
		return e.Amount
	}
	return -e.Amount
}

// LiveEntries leaves out the cancelled entries and their counter-entries.
func LiveEntries(entries []Entry) []Entry {
	off := map[int64]bool{}
	for _, e := range entries {
		if e.Cancels != 0 {
			off[e.Cancels], off[e.Seq] = true, true
		}
	}
	return slices.DeleteFunc(slices.Clone(entries), func(e Entry) bool { return off[e.Seq] })
}

// MatchBank compares the statements with the ledger, latest line first. An
// entry written from a line stays tied to it. Otherwise the amounts must be
// equal and the dates close, and an entry explains one line only.
func MatchBank(txs []BankTx, entries []Entry, dues []Due, recv []Receivables) []BankLine {
	lines := make([]BankLine, len(txs))
	for i, t := range txs {
		lines[i].BankTx = t
	}
	slices.SortStableFunc(lines, func(a, b BankLine) int { return a.Date.Compare(b.Date.Time) })
	live := LiveEntries(entries)
	used := make([]bool, len(live))
	tied := map[string]int{}
	byAmount := map[Cents][]int{}
	for i, e := range live {
		if e.Bank != "" {
			tied[e.Bank] = i
		} else {
			byAmount[e.signed()] = append(byAmount[e.signed()], i)
		}
	}
	for i := range lines {
		if j, ok := tied[lines[i].Key]; ok {
			lines[i].Entry, used[j] = &live[j], true
		}
	}
	// The name first, then the closest dates, so that a line does not take
	// the entry of another.
	for step := 0; step <= 2*bankDays+1; step++ {
		byName, gap := step <= bankDays, step%(bankDays+1)
		for i := range lines {
			l := &lines[i]
			if !l.Todo() {
				continue
			}
			for _, j := range byAmount[l.Amount] {
				e := &live[j]
				if days := daysBetween(e.Date, l.Date); used[j] || max(days, -days) != gap || e.Account != "" && !strings.EqualFold(e.Account, l.Account) {
					continue
				}
				if byName && !named(l.BankTx, e.Party) || !byName && !direct(*e) {
					continue
				}
				l.Entry, used[j] = e, true
				break
			}
		}
	}
	given := RefundsBySeq(entries)
	for i := range lines {
		if l := &lines[i]; l.Todo() {
			l.Due = dueFor(l.BankTx, dues)
			if l.Due == nil {
				l.Invoice = invoiceFor(l.BankTx, recv, live)
				l.Refund = refundFor(l.BankTx, live, given)
			}
		}
	}
	slices.Reverse(lines)
	return lines
}

// named: every word of the name is in the line.
func named(t BankTx, party string) bool {
	name, _, _ := strings.Cut(strings.ToUpper(party), "<")
	text := strings.ToUpper(t.Party + " " + t.Label)
	words := strings.Fields(name)
	return len(words) > 0 && !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(text, w) })
}

// direct: the payment shows on the bank account by itself. What customers
// pay by card or PayPal arrives grouped, and hosting prices repeat: the
// amount alone proves nothing.
func direct(e Entry) bool {
	if e.Kind != Receipt || e.Amount < 0 {
		return true
	}
	m := strings.ToLower(e.Method) // the billing systems have their own names
	return slices.ContainsFunc([]string{"transfer", "virement", "bank", "sepa", "cheque", "check"}, func(v string) bool { return strings.Contains(m, v) && !strings.Contains(m, "checkout") })
}

var taxWords = []string{"DGFIP", "IMPOT", "IMPÔT", "CFE"}

// names: one of the words is in the line.
func (t BankTx) names(words ...string) bool {
	in := strings.FieldsFunc(strings.ToUpper(t.Party+" "+t.Label), func(r rune) bool { return !unicode.IsLetter(r) })
	return slices.ContainsFunc(in, func(w string) bool {
		return slices.ContainsFunc(words, func(x string) bool { return strings.HasPrefix(w, x) })
	})
}

// EntryKind is the register the line most likely belongs to.
func (t BankTx) EntryKind() Kind {
	switch {
	case t.Amount > 0:
		return Receipt
	case t.names("URSSAF") || t.names(taxWords...):
		return Levy
	}
	return Purchase
}

// dueFor finds the open deadline with the amount of the line, or named by
// it when the amount is an estimate. The closest deadline wins.
func dueFor(t BankTx, dues []Due) *Due {
	var best *Due
	gap := 46
	for i := range dues {
		d := &dues[i]
		if !d.Open() || d.Running || (d.Kind == Receipt) != (t.Amount > 0) {
			continue
		}
		same := !d.Unknown && d.Remaining == max(t.Amount, -t.Amount)
		switch d.Origin {
		case OriginURSSAF:
			same = t.names("URSSAF")
		case OriginCFE:
			same = t.names(taxWords...)
		}
		days := daysBetween(d.Date, t.Date)
		if days = max(days, -days); same && days < gap {
			best, gap = d, days
		}
	}
	return best
}

// refundFor finds the latest receipt that money sent to a customer may give
// back. The name decides: a partial amount proves nothing.
func refundFor(t BankTx, live []Entry, given map[int64]Refunds) *Entry {
	if t.EntryKind() != Purchase {
		return nil
	}
	var best *Entry
	for i := range live {
		e := &live[i]
		if !e.Refundable(given[e.Seq]) || -t.Amount > e.Amount-given[e.Seq].Amount || e.Date.After(t.Date.Time) || daysBetween(e.Date, t.Date) > 366 || !named(t, e.Party) {
			continue
		}
		if best == nil || !e.Date.Before(best.Date.Time) {
			best = e
		}
	}
	return best
}

// invoiceFor: only when a single unpaid invoice has this amount, or the
// payer's name tells which one.
func invoiceFor(t BankTx, recv []Receivables, live []Entry) *OpenInvoice {
	if t.Amount <= 0 {
		return nil
	}
	paid := map[[2]string]bool{}
	for _, e := range live {
		paid[[2]string{e.Source, e.ExternalID}] = true
	}
	var same, sure []*OpenInvoice
	for i := range recv {
		for j := range recv[i].Invoices {
			inv := &recv[i].Invoices[j]
			if inv.Amount != t.Amount || paid[[2]string{inv.Source, inv.ExternalID}] {
				continue
			}
			same = append(same, inv)
			if named(t, inv.Party) {
				sure = append(sure, inv)
			}
		}
	}
	if len(sure) == 1 {
		return sure[0]
	}
	if len(same) == 1 {
		return same[0]
	}
	return nil
}

// BankImport sums up one imported file.
type BankImport struct {
	ID, Account, Format, By string
	At                      time.Time
	From, To                Date
	Count                   int
}

// BankImports lists the files behind the lines, latest first.
func BankImports(txs []BankTx) []BankImport {
	at := map[string]int{}
	var out []BankImport
	for _, t := range txs {
		i, ok := at[t.Import]
		if !ok {
			i = len(out)
			at[t.Import] = i
			out = append(out, BankImport{ID: t.Import, Account: t.Account, Format: t.Format, By: t.ImportedBy, At: t.ImportedAt, From: t.Date, To: t.Date})
		}
		m := &out[i]
		m.Count++
		if t.Date.Before(m.From.Time) {
			m.From = t.Date
		}
		if t.Date.After(m.To.Time) {
			m.To = t.Date
		}
	}
	slices.SortStableFunc(out, func(a, b BankImport) int { return b.At.Compare(a.At) })
	return out
}
