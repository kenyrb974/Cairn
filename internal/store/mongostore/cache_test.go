package mongostore

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
)

// Two Cairn on one database: what one keeps in memory never hides what the
// other wrote, nor a change made in the database itself.
func TestKeptInMemory(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set")
	}
	ctx := t.Context()
	db := fmt.Sprintf("cairn_test_cache_%d", time.Now().UnixNano())
	var two [2]*Store
	for i := range two {
		s, err := Open(ctx, Options{URI: uri, Database: db})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close(context.Background())
		two[i] = s
	}
	a, b := two[0], two[1]
	defer a.db.Drop(context.Background())

	at := time.Now().UTC().Truncate(time.Millisecond)
	for i, name := range []string{"first", "second", "same instant"} {
		if err := b.SaveInventory(ctx, &core.Inventory{CollectedAt: at.Add(time.Duration(min(i, 1)) * time.Second), Servers: []core.Server{{Name: name}, {Name: "x"}, {Name: "y"}}}); err != nil {
			t.Fatal(err)
		}
		inv, err := a.LatestInventory(ctx)
		if err != nil || inv.Servers[0].Name != name {
			t.Fatalf("after %q: %+v, %v", name, inv, err)
		}
	}
	// Readers may add to their copy at the same time.
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			inv, err := a.LatestInventory(ctx)
			if err != nil {
				t.Error(err)
				return
			}
			inv.Servers = append(inv.Servers, core.Server{Name: "mine"})
			inv.Services = append(inv.Services, core.Service{Name: "mine"})
		})
	}
	wg.Wait()
	if inv, _ := a.LatestInventory(ctx); len(inv.Servers) != 3 || len(inv.Services) != 0 {
		t.Errorf("a reader changed what the others see: %+v", inv)
	}

	book := &finance.Ledger{Store: b, Now: time.Now, Actor: "test"}
	add := func(kind finance.Kind, day int) {
		t.Helper()
		if _, err := book.Append(ctx, finance.Entry{Kind: kind, Date: finance.Date{Time: time.Date(2026, 1, day, 0, 0, 0, 0, time.UTC)}, Amount: 100, Party: "p", Method: "card", Reference: "r"}); err != nil {
			t.Fatal(err)
		}
	}
	if all, err := a.Entries(ctx, finance.EntryFilter{}); err != nil || len(all) != 0 {
		t.Fatalf("empty ledger: %v, %v", all, err)
	}
	for i := 1; i <= 3; i++ {
		add(finance.Receipt, i)
		all, err := a.Entries(ctx, finance.EntryFilter{})
		if err != nil || len(all) != i || finance.Verify(all) != nil {
			t.Fatalf("after %d lines: %d, %v", i, len(all), err)
		}
		all[0].Amount = 999 // a caller's own list
	}
	add(finance.Purchase, 2)
	day := func(d int) time.Time { return time.Date(2026, 1, d, 0, 0, 0, 0, time.UTC) }
	for _, tc := range []struct {
		f    finance.EntryFilter
		want int
	}{{finance.EntryFilter{Kind: finance.Receipt}, 3}, {finance.EntryFilter{Kind: finance.Purchase}, 1}, {finance.EntryFilter{From: day(2)}, 3},
		{finance.EntryFilter{To: day(2)}, 3}, {finance.EntryFilter{Kind: finance.Receipt, From: day(2), To: day(2)}, 1}, {finance.EntryFilter{From: day(9)}, 0}} {
		if got, err := a.Entries(ctx, tc.f); err != nil || len(got) != tc.want {
			t.Errorf("%+v: %d lines, %v, want %d", tc.f, len(got), err, tc.want)
		}
	}

	// Someone changes an old line in MongoDB: the check sees it.
	if _, err := b.db.Collection("ledger").UpdateOne(ctx, by("seq", 1), bson.D{{Key: "$set", Value: bson.D{{Key: "party", Value: "other"}}}}); err != nil {
		t.Fatal(err)
	}
	all, err := finance.StoredEntries(ctx, a)
	if err != nil || finance.Verify(all) == nil {
		t.Errorf("a changed line was not seen: %v", err)
	}
	// The ledger is replaced, by a restore for example.
	if err := b.db.Collection("ledger").Drop(ctx); err != nil {
		t.Fatal(err)
	}
	if all, err := a.Entries(ctx, finance.EntryFilter{}); err != nil || len(all) != 0 {
		t.Errorf("emptied ledger: %d lines, %v", len(all), err)
	}
	add(finance.Receipt, 5)
	if all, err := a.Entries(ctx, finance.EntryFilter{}); err != nil || len(all) != 1 || all[0].Party != "p" {
		t.Errorf("replaced ledger: %+v, %v", all, err)
	}
}
