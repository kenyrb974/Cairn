package finance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type Kind string

const (
	Receipt  Kind = "receipt"  // livre des recettes
	Purchase Kind = "purchase" // registre des achats
	// Levy is a contribution or tax paid (URSSAF, CFE...). It is not a
	// purchase, and the report leaves it out: it already counts these as
	// estimates.
	Levy Kind = "levy"
)

// Entry is one immutable line of the receipts book or purchases register.
// Corrections are new entries with Cancels set, never edits.
type Entry struct {
	Seq        int64     `json:"seq" bson:"seq"`
	Kind       Kind      `json:"kind" bson:"kind"`
	Date       Date      `json:"date" bson:"date"`     // date of payment (encaissement / paiement)
	Amount     Cents     `json:"amount" bson:"amount"` // negative for refunds and cancellations
	Party      string    `json:"party" bson:"party"`   // client (receipts) or supplier (purchases)
	Method     string    `json:"method" bson:"method"` // card, transfer, paypal, cash, cheque...
	Reference  string    `json:"reference" bson:"reference"`
	Source     string    `json:"source,omitempty" bson:"source,omitempty"`           // e.g. clientxcms:main, manual
	ExternalID string    `json:"external_id,omitempty" bson:"external_id,omitempty"` // invoice id in the source
	Category   string    `json:"category,omitempty" bson:"category,omitempty"`
	Node       string    `json:"node,omitempty" bson:"node,omitempty"`
	Products   []string  `json:"products,omitempty" bson:"products,omitempty"`
	Services   []string  `json:"services,omitempty" bson:"services,omitempty"`
	Note       string    `json:"note,omitempty" bson:"note,omitempty"`
	Account    string    `json:"account,omitempty" bson:"account,omitempty"` // card or bank account used
	Bill       string    `json:"bill,omitempty" bson:"bill,omitempty"`       // Due.Key this entry pays
	Settles    bool      `json:"settles,omitempty" bson:"settles,omitempty"` // nothing is left to pay, whatever the amount
	Planned    string    `json:"planned,omitempty" bson:"planned,omitempty"` // charge of finance.json, already counted by the report
	Bank       string    `json:"bank,omitempty" bson:"bank,omitempty"`       // BankTx.Key this entry was written from
	Cancels    int64     `json:"cancels,omitempty" bson:"cancels,omitempty"`
	Refunds    int64     `json:"refunds,omitempty" bson:"refunds,omitempty"` // receipt this negative one gives back, in part or in full
	RecordedAt time.Time `json:"recorded_at" bson:"recorded_at"`
	RecordedBy string    `json:"recorded_by" bson:"recorded_by"`
	PrevHash   string    `json:"prev_hash" bson:"prev_hash"`
	Hash       string    `json:"hash" bson:"hash"`
}

// computeHash covers every field except Hash itself.
func (e Entry) computeHash() string {
	e.Hash = ""
	e.RecordedAt = e.RecordedAt.UTC() // storage may hand back another zone
	raw, _ := json.Marshal(e)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

var (
	// ErrDuplicate: same seq, or same (source, external_id, kind) already written.
	ErrDuplicate = errors.New("entry already recorded")
	ErrSeqTaken  = errors.New("sequence number already used")
)

type EntryFilter struct {
	Kind     Kind
	From, To time.Time // inclusive days; zero means unbounded
}

// LedgerStore persists entries. It never updates or deletes.
type LedgerStore interface {
	LastEntry(ctx context.Context) (*Entry, error) // nil, nil when empty
	InsertEntry(ctx context.Context, e Entry) error
	Entries(ctx context.Context, f EntryFilter) ([]Entry, error) // ordered by seq
}

// StoredEntries reads the whole ledger to verify it. A store that keeps
// entries in memory reads them from the database again.
func StoredEntries(ctx context.Context, st LedgerStore) ([]Entry, error) {
	if r, ok := st.(interface {
		StoredEntries(context.Context) ([]Entry, error)
	}); ok {
		return r.StoredEntries(ctx)
	}
	return st.Entries(ctx, EntryFilter{})
}

type Ledger struct {
	Store LedgerStore
	Now   func() time.Time
	Actor string
}

// Append validates, chains and writes an entry. Seq, PrevHash, Hash,
// RecordedAt and RecordedBy are set here.
func (l *Ledger) Append(ctx context.Context, e Entry) (Entry, error) {
	if err := l.valid(e); err != nil {
		return e, err
	}
	for range maxAttempts {
		last, err := l.Store.LastEntry(ctx)
		if err != nil {
			return e, err
		}
		e, err = l.insertAfter(ctx, last, e)
		if errors.Is(err, ErrSeqTaken) {
			continue // someone else appended meanwhile
		}
		return e, err
	}
	return e, errBusy
}

func (l *Ledger) valid(e Entry) error {
	if e.Kind != Receipt && e.Kind != Purchase && e.Kind != Levy {
		return fmt.Errorf("invalid kind %q", e.Kind)
	}
	if e.Date.IsZero() || e.Amount == 0 {
		return errors.New("date and a non-zero amount are required")
	}
	if e.Kind == Receipt && (e.Party == "" || e.Method == "" || e.Reference == "") {
		return errors.New("a receipt needs the client, the payment method and a reference (livre des recettes)")
	}
	if e.Kind != Receipt && (e.Party == "" || e.Method == "" || e.Reference == "") {
		return errors.New("a purchase or a levy needs the payee, the payment method and a reference")
	}
	if l.Actor == "" {
		return errors.New("actor required")
	}
	return nil
}

// follower appends many entries in a row: it remembers the last one it wrote
// instead of asking for it each time. Two entries cannot have one number: if
// someone else wrote meanwhile, the store refuses and the last one is read
// again.
type follower struct {
	l    *Ledger
	last *Entry
}

func (f *follower) append(ctx context.Context, e Entry) (Entry, error) {
	if f.last != nil {
		if err := f.l.valid(e); err != nil {
			return e, err
		}
		made, err := f.l.insertAfter(ctx, f.last, e)
		if err == nil {
			f.last = &made
		}
		if !errors.Is(err, ErrSeqTaken) {
			return made, err
		}
	}
	made, err := f.l.Append(ctx, e)
	if err == nil {
		f.last = &made
	}
	return made, err
}

const maxAttempts = 5

var errBusy = errors.New("ledger busy, retry later")

// insertAfter chains e to last (nil: empty book) and writes it. It fails
// with ErrSeqTaken when last is no longer the last entry.
func (l *Ledger) insertAfter(ctx context.Context, last *Entry, e Entry) (Entry, error) {
	e.Seq, e.PrevHash = 1, ""
	if last != nil {
		e.Seq, e.PrevHash = last.Seq+1, last.Hash
	}
	// Millisecond UTC precision survives every storage round-trip.
	e.RecordedAt = l.Now().UTC().Truncate(time.Millisecond)
	e.RecordedBy = l.Actor
	e.Hash = e.computeHash()
	return e, l.Store.InsertEntry(ctx, e)
}

// Cancel writes the counter-entry of seq. The original stays untouched.
// The counter-entry follows the very book that was checked: if anything
// was added meanwhile, the check is done again, so that two requests at
// the same time cannot cancel an entry twice.
func (l *Ledger) Cancel(ctx context.Context, seq int64, reason string) (Entry, error) {
	if l.Actor == "" {
		return Entry{}, errors.New("actor required")
	}
	for range maxAttempts {
		e, err := l.cancelOnce(ctx, seq, reason)
		if !errors.Is(err, ErrSeqTaken) {
			return e, err
		}
	}
	return Entry{}, errBusy
}

func (l *Ledger) cancelOnce(ctx context.Context, seq int64, reason string) (Entry, error) {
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
			return Entry{}, fmt.Errorf("entry %d is already cancelled by entry %d", seq, all[i].Seq)
		}
	}
	if orig == nil {
		return Entry{}, fmt.Errorf("entry %d not found", seq)
	}
	if orig.Cancels != 0 {
		return Entry{}, fmt.Errorf("entry %d is itself a cancellation", seq)
	}
	if RefundsBySeq(all)[seq].Count > 0 {
		return Entry{}, ErrHasRefunds
	}
	c := *orig
	c.Amount = -orig.Amount
	c.Cancels = seq
	c.ExternalID = ""
	c.Note = "Annulation de l'écriture " + fmt.Sprint(seq) + " : " + reason
	return l.insertAfter(ctx, &all[len(all)-1], c)
}

// Verify checks the chain: consecutive seq and matching hashes.
func Verify(entries []Entry) error {
	prev := ""
	for i, e := range entries {
		if e.Seq != int64(i+1) {
			return fmt.Errorf("entry at position %d has seq %d: missing or reordered entries", i+1, e.Seq)
		}
		if e.PrevHash != prev {
			return fmt.Errorf("entry %d: previous hash does not match: an earlier entry was changed or removed", e.Seq)
		}
		if e.computeHash() != e.Hash {
			return fmt.Errorf("entry %d: content does not match its hash: it was modified", e.Seq)
		}
		prev = e.Hash
	}
	return nil
}
