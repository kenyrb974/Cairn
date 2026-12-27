package mongostore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
)

func openTest(t *testing.T, name string) *Store {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set")
	}
	s, err := Open(t.Context(), Options{URI: uri, Database: fmt.Sprintf("cairn_test_%s_%d", name, time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = s.db.Drop(ctx)
		_ = s.Close(ctx)
	})
	return s
}

func TestInstances(t *testing.T) {
	s, ctx := openTest(t, "instances"), t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for i, id := range []string{"a", "b"} {
		must(s.SignInstance(ctx, store.Instance{ID: id, Host: "$host-" + id, Version: "1", Started: time.Now().Add(time.Duration(i) * time.Second)}))
	}
	if ok, _, err := s.Hold(ctx, "b", "host-b"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	list, err := s.Instances(ctx)
	if err != nil || len(list) != 2 || !list[0].Active || list[0].ID != "b" || list[0].Host != "$host-b" || list[1].Active {
		t.Fatalf("%+v %v", list, err)
	}
	// One stops: a restore must still see the other.
	must(s.Beat(ctx, true))
	must(s.Beat(ctx, false))
	must(s.LeaveInstance(ctx, "b"))
	if on, _, err := s.Running(ctx); !on || err != nil {
		t.Errorf("the other Cairn is not seen: %v %v", on, err)
	}
	must(s.LeaveInstance(ctx, "a"))
	if on, _, err := s.Running(ctx); on || err != nil {
		t.Errorf("nobody is left: %v %v", on, err)
	}
}

func TestConsoleSessions(t *testing.T) {
	s, ctx := openTest(t, "sessions"), t.Context()
	now := time.Now().UTC().Truncate(time.Millisecond)
	x := store.ConsoleSession{Hash: "h", User: "keny", Stamp: "s", Issuer: "i", Subject: "1", Created: now, Seen: now, Expires: now.Add(time.Hour)}
	if err := s.CreateConsoleSession(ctx, x); err != nil {
		t.Fatal(err)
	}
	if err := s.ConsoleSessionSeen(ctx, "h", now.Add(time.Minute), now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err := s.ConsoleSession(ctx, "h")
	x.Seen, x.Expires = now.Add(time.Minute), now.Add(2*time.Hour)
	if err != nil || !got.Seen.Equal(x.Seen) || !got.Expires.Equal(x.Expires) || got.User != "keny" || got.Issuer != "i" {
		t.Errorf("%+v %v", got, err)
	}
	if list, err := s.ConsoleSessionsFrom(ctx, "i"); err != nil || len(list) != 1 {
		t.Errorf("%v %v", list, err)
	}
	if err := s.EndConsoleSessionsOf(ctx, "keny"); err != nil {
		t.Fatal(err)
	}
	if err := s.ConsoleSessionSeen(ctx, "h", now, now); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a visit opened a closed session again: %v", err)
	}
}
