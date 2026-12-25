package mongostore

import (
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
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
