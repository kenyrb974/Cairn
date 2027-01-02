package finance

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// Payment is a paid invoice (or a refund, with a negative amount) read
// from a billing system.
type Payment struct {
	Source     string // e.g. clientxcms:main
	ExternalID string // unique per source, e.g. invoice id, "<id>-refund"
	Date       time.Time
	// WallClock: Date has no real zone (WHMCS gives local server time).
	// Its calendar day is used as is, without conversion.
	WallClock bool
	Amount    Cents
	Currency  string // ISO code; empty: euro. Another one is not written.
	Party     string
	Method    string
	Reference string
	Services  []string // core.SourceRef strings of the services paid
	// Credit: paid with money the customer had left on their account. It came
	// in earlier, with the deposit: a second receipt would count it twice.
	Credit bool
}

// PaymentSource is implemented by billing adapters.
type PaymentSource interface {
	Name() string
	Payments(ctx context.Context, since time.Time) ([]Payment, error)
}

// NewPaymentSource is implemented by a source that needs one more call per
// payment to know the services paid. It may leave Services empty for a
// payment that is recorded already.
type NewPaymentSource interface {
	NewPayments(ctx context.Context, since time.Time, recorded func(source, externalID string) bool) ([]Payment, error)
}

type SyncResult struct {
	Source   string
	Added    int
	Skipped  int // already in the ledger
	Zero     int // free invoices: paid, but no receipt
	Foreign  int // paid in another currency than the euro: left out
	Credit   int // paid with the credit of the customer: left out
	Err      error
	Unplaced int // new payments whose node could not be found
}

// Sync writes new payments into the receipts book, oldest first.
// Payments already recorded (same source and external id) are skipped,
// so running it twice is harmless.
// loc is the business time zone: the day of payment is taken there.
func Sync(ctx context.Context, l *Ledger, sources []PaymentSource, inv *core.Inventory, s *Settings, since time.Time, loc *time.Location) []SyncResult {
	return SyncFollowed(ctx, l, sources, inv, s, since, loc, func(int, int) {})
}

// foreign: the ledger is in euros, and Cairn knows no exchange rate.
func foreign(currency string) bool { return currency != "" && !strings.EqualFold(currency, "EUR") }

// SyncFollowed is Sync, telling how many payments of a source were seen.
func SyncFollowed(ctx context.Context, l *Ledger, sources []PaymentSource, inv *core.Inventory, s *Settings, since time.Time, loc *time.Location, seen func(done, total int)) []SyncResult {
	att := newAttributor(inv, s)
	var out []SyncResult
	book, bookErr := l.Store.Entries(ctx, EntryFilter{Kind: Receipt}) // to settle the refunds
	inBook := map[[2]string]bool{}
	for _, e := range book {
		if e.ExternalID != "" {
			inBook[[2]string{e.Source, e.ExternalID}] = true
		}
	}
	given, w := newRefundIndex(book), &follower{l: l}
	recorded := func(source, id string) bool { return inBook[[2]string{source, id}] }
	for _, src := range sources {
		res := SyncResult{Source: src.Name()}
		var pays []Payment
		err := bookErr
		if err == nil {
			if n, ok := src.(NewPaymentSource); ok {
				pays, err = n.NewPayments(ctx, since, recorded)
			} else {
				pays, err = src.Payments(ctx, since)
			}
		}
		if err != nil {
			res.Err = err
			out = append(out, res)
			continue
		}
		sort.SliceStable(pays, func(i, j int) bool { return pays[i].Date.Before(pays[j].Date) })
		for i, p := range pays {
			if res.Err = ctx.Err(); res.Err != nil {
				break
			}
			seen(i, len(pays))
			if p.Amount == 0 {
				res.Zero++
				continue
			}
			if recorded(p.Source, p.ExternalID) {
				res.Skipped++
				continue
			}
			if foreign(p.Currency) {
				res.Foreign++
				continue
			}
			refunds, left := given.settle(p)
			if p.Credit && refunds == 0 { // the refund of one written by an older Cairn still is
				res.Credit++
				continue
			}
			if left == 0 { // already given back in parts
				res.Skipped++
				continue
			}
			node, products := att.place(p.Services)
			e, err := w.append(ctx, Entry{
				Kind: Receipt, Date: payDay(p, loc), Amount: left, Refunds: refunds,
				Party: p.Party, Method: p.Method, Reference: p.Reference,
				Source: p.Source, ExternalID: p.ExternalID, Node: node, Products: products, Services: p.Services,
			})
			switch {
			case errors.Is(err, ErrDuplicate):
				res.Skipped++
			case err != nil:
				res.Err = fmt.Errorf("%s %s: %w", p.Source, p.ExternalID, err)
			default:
				res.Added++
				if node == "" {
					res.Unplaced++
				}
				given.add(e)
			}
			if res.Err != nil {
				break
			}
		}
		out = append(out, res)
	}
	return out
}

// attributor maps services to a configured node and to product refs,
// through the inventory links (service -> server -> panel node).
type attributor struct {
	serviceNode    map[string]string // service ref -> NodeCost name
	serviceProduct map[string]string // service ref -> product ref
}

func newAttributor(inv *core.Inventory, s *Settings) *attributor {
	a := &attributor{serviceNode: map[string]string{}, serviceProduct: map[string]string{}}
	if inv == nil {
		return a
	}
	// A receipt is written once: a panel that is down for an hour must not
	// cost it its machine for ever.
	inv = inv.Known()
	nodeByRef := map[string]string{}
	for _, n := range s.Nodes {
		if n.Inventory != "" {
			nodeByRef[n.Inventory] = n.Name
		}
	}
	serverNode := map[string]string{}
	for _, srv := range inv.Servers {
		if srv.NodeID != "" {
			ref := core.SourceRef{System: srv.Ref.System, Instance: srv.Ref.Instance, ID: srv.NodeID}
			serverNode[srv.Ref.String()] = nodeByRef[ref.String()]
		}
	}
	for _, l := range inv.Links {
		if l.Safe() {
			if n := serverNode[l.Server.String()]; n != "" {
				a.serviceNode[l.Service.String()] = n
			}
		}
	}
	for _, svc := range inv.Services {
		if svc.Product != "" {
			a.serviceProduct[svc.Ref.String()] = core.SourceRef{System: svc.Ref.System, Instance: svc.Ref.Instance, ID: svc.Product}.String()
		}
	}
	return a
}

// place returns the node only when every service is on the same node.
func (a *attributor) place(services []string) (string, []string) {
	node := ""
	var products []string
	seen := map[string]bool{}
	for i, s := range services {
		n := a.serviceNode[s]
		if i == 0 {
			node = n
		} else if n != node {
			node = ""
		}
		if p := a.serviceProduct[s]; p != "" && !seen[p] {
			seen[p] = true
			products = append(products, p)
		}
	}
	return node, products
}

// DayIn returns the calendar day of t in loc, as a UTC midnight Date.
func DayIn(t time.Time, loc *time.Location) Date {
	y, m, d := t.In(loc).Date()
	return Date{time.Date(y, m, d, 0, 0, 0, 0, time.UTC)}
}

func payDay(p Payment, loc *time.Location) Date {
	if p.WallClock {
		return DayIn(p.Date, time.UTC)
	}
	return DayIn(p.Date, loc)
}
