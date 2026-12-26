package mongostore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/kenyrb974/cairn/internal/turn"
)

func TestOneHolder(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_holder_%d", time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.db.Drop(ctx); _ = s.Close(ctx) }()

	// Starting together, one wins.
	var won atomic.Int32
	var winner atomic.Value
	var all sync.WaitGroup
	for i := range 8 {
		all.Go(func() {
			who := fmt.Sprint("p", i)
			ok, _, err := s.Hold(ctx, who, "host-"+who)
			if err != nil {
				t.Error(err)
			}
			if ok {
				won.Add(1)
				winner.Store(who)
			}
		})
	}
	all.Wait()
	if won.Load() != 1 {
		t.Fatalf("%d holders", won.Load())
	}
	who := winner.Load().(string)
	hold := func(who string) (bool, string) {
		t.Helper()
		ok, host, err := s.Hold(ctx, who, "host-"+who)
		if err != nil {
			t.Fatal(err)
		}
		return ok, host
	}
	if ok, _ := hold(who); !ok {
		t.Error("the holder cannot stay")
	}
	if ok, host := hold("late"); ok || host != "host-"+who {
		t.Errorf("a second one: %v, held by %q", ok, host)
	}
	if err := s.Release(ctx, "late"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := hold("late"); ok {
		t.Error("released by someone else")
	}
	// The holder was killed: its place is free after a while, not before.
	silent := func(d time.Duration) {
		if _, err := s.db.Collection("meta").UpdateOne(ctx, bson.D{{Key: "_id", Value: "holder"}},
			bson.D{{Key: "$set", Value: bson.D{{Key: "at", Value: time.Now().Add(-d)}}}}); err != nil {
			t.Fatal(err)
		}
	}
	silent(HoldFor - 20*time.Second)
	if ok, _ := hold("late"); ok {
		t.Error("taken too early")
	}
	silent(HoldFor + 20*time.Second)
	if ok, _ := hold("late"); !ok {
		t.Error("never freed")
	}
	if ok, _ := hold(who); ok {
		t.Error("two holders after a takeover")
	}
	if err := s.Release(ctx, "late"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := hold(who); !ok {
		t.Error("not freed by its holder")
	}
}

// The place of an action is not the one of the background work.
func TestActionPlace(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_action_%d", time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.db.Drop(ctx); _ = s.Close(ctx) }()
	if ok, _, err := s.Hold(ctx, "web", "a"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	one, two := &turn.Shared{Place: s, Beat: time.Hour, Logf: t.Logf}, &turn.Shared{Place: s, Beat: time.Hour, Logf: t.Logf}
	if !one.TryLock() || two.TryLock() {
		t.Fatal("not one at a time")
	}
	one.Unlock()
	// Taking and freeing at the same moment is no error, and never two at once.
	var inside atomic.Int32
	var all sync.WaitGroup
	for _, l := range []turn.Lock{one, two} {
		all.Go(func() {
			for range 10 {
				if !turn.Wait(ctx, l) {
					t.Error("no turn")
					return
				}
				if inside.Add(1) != 1 {
					t.Error("two at once")
				}
				inside.Add(-1)
				l.Unlock()
			}
		})
	}
	all.Wait()
	if ok, _, _ := s.Hold(ctx, "other", "b"); ok {
		t.Error("an action freed the background work")
	}
}

// Two consoles of one database never have the same server at once.
func TestPlaces(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_places_%d", time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.db.Drop(ctx); _ = s.Close(ctx) }()
	const a, b, c = "pterodactyl:eu:1", "pterodactyl:eu:2", "pterodactyl:eu:3"
	one, two := &turn.Keys{Places: s, Beat: time.Hour, Logf: t.Logf}, &turn.Keys{Places: s, Beat: time.Hour, Logf: t.Logf}
	free, err := one.Take(ctx, a, b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := two.Take(ctx, c, b); !errors.Is(err, turn.ErrHeld) {
		t.Fatalf("taken twice: %v", err)
	}
	other, err := two.Take(ctx, c) // left free by the refusal
	if err != nil {
		t.Fatal(err)
	}
	other()
	if ok, _, err := s.HoldAction(ctx, "x", "h"); !ok || err != nil {
		t.Errorf("a server blocks the others: %v", err)
	}
	free()
	if n, err := s.db.Collection("meta").CountDocuments(ctx, bson.D{{Key: "_id", Value: bson.D{{Key: "$regex", Value: "^use:"}}}}); err != nil || n != 0 {
		t.Errorf("%d places left behind, %v", n, err)
	}
	var inside atomic.Int32
	var all sync.WaitGroup
	for _, k := range []*turn.Keys{one, two} {
		all.Go(func() {
			for range 20 {
				free, err := k.Take(ctx, a, b)
				if errors.Is(err, turn.ErrHeld) {
					time.Sleep(time.Millisecond)
					continue
				}
				if err != nil {
					t.Error(err)
					return
				}
				if inside.Add(1) != 1 {
					t.Error("two at once")
				}
				inside.Add(-1)
				free()
			}
		})
	}
	all.Wait()
}
