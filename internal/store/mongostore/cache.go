package mongostore

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
)

// Every page needs the last inventory, and many the whole ledger. Decoding
// them again each time took most of the time of a page, and gigabytes of
// memory with several people at once. Both are kept decoded here. Each read
// still asks the database, with one small query, whether they are the last:
// another Cairn, or a command, may have written since.

type inventoryCache struct {
	mu  sync.Mutex // held while decoding: ten pages at once decode it once
	id  bson.ObjectID
	inv *core.Inventory
}

type ledgerCache struct {
	mu      sync.Mutex
	entries []finance.Entry // ordered by seq
}

// newestFirst has its own index. The one that expires old inventories holds
// the date only: with it, MongoDB would read them all and sort them.
var newestFirst = bson.D{{Key: "collected_at", Value: -1}, {Key: "_id", Value: -1}}

func (s *Store) latestInventory(ctx context.Context) (*core.Inventory, error) {
	c := &s.inventory
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil { // gave up while waiting
		return nil, err
	}
	last := options.FindOne().SetSort(newestFirst)
	var head struct {
		ID bson.ObjectID `bson:"_id"`
	}
	coll := s.db.Collection("inventories")
	err := coll.FindOne(ctx, bson.D{}, last.SetProjection(bson.D{{Key: "_id", Value: 1}})).Decode(&head)
	if errors.Is(err, mongo.ErrNoDocuments) {
		c.inv = nil
		return nil, store.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if c.inv == nil || c.id != head.ID {
		var d inventoryDoc
		err := coll.FindOne(ctx, by("_id", head.ID)).Decode(&d)
		if errors.Is(err, mongo.ErrNoDocuments) { // expired in between
			return nil, store.ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		inv, err := d.inventory()
		if err != nil {
			return nil, err
		}
		clip(inv)
		c.id, c.inv = head.ID, inv
	}
	out := *c.inv // the lists are shared: nobody may change what is in them
	return &out, nil
}

// clip takes the spare room of the lists away: an append by one reader then
// makes its own list instead of writing in the one that all share.
func clip(inv *core.Inventory) {
	v := reflect.ValueOf(inv).Elem()
	for i := range v.NumField() {
		if f := v.Field(i); f.Kind() == reflect.Slice {
			f.SetCap(f.Len())
		}
	}
}

// ledgerEntries returns the ledger. It is append-only: only what was added since
// the last read is fetched.
func (s *Store) ledgerEntries(ctx context.Context) ([]finance.Entry, error) {
	c := &s.ledger
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if n := len(c.entries); n > 0 {
		last := c.entries[n-1]
		// The last known one is read again: it is still there unless the
		// ledger was replaced, by a restore for example.
		more, err := s.findEntries(ctx, bson.D{{Key: "seq", Value: bson.D{{Key: "$gte", Value: last.Seq}}}})
		if err != nil {
			return nil, err
		}
		if len(more) > 0 && more[0].Seq == last.Seq && more[0].Hash == last.Hash {
			c.entries = append(c.entries, more[1:]...)
			return c.entries, nil
		}
	}
	all, err := s.findEntries(ctx, bson.D{})
	if err != nil {
		return nil, err
	}
	c.entries = all
	return all, nil
}

func (s *Store) findEntries(ctx context.Context, q bson.D) ([]finance.Entry, error) {
	cur, err := s.db.Collection("ledger").Find(ctx, q, options.Find().SetSort(bson.D{{Key: "seq", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var out []finance.Entry
	return out, cur.All(ctx, &out)
}

// Entries gives a list of its own to each caller, who may sort it.
func (s *Store) Entries(ctx context.Context, f finance.EntryFilter) ([]finance.Entry, error) {
	all, err := s.ledgerEntries(ctx)
	if err != nil {
		return nil, err
	}
	if f == (finance.EntryFilter{}) {
		return slices.Clone(all), nil
	}
	var out []finance.Entry
	for _, e := range all {
		if (f.Kind == "" || e.Kind == f.Kind) && !before(e.Date.Time, f.From) && (f.To.IsZero() || !e.Date.After(f.To)) {
			out = append(out, e)
		}
	}
	return out, nil
}

func before(t, limit time.Time) bool { return !limit.IsZero() && t.Before(limit) }

// StoredEntries reads the whole ledger from the database, as it is now: to
// check that nobody changed it, what is kept in memory proves nothing.
func (s *Store) StoredEntries(ctx context.Context) ([]finance.Entry, error) {
	return s.findEntries(ctx, bson.D{})
}
