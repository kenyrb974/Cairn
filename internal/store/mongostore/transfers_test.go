package mongostore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

func TestTransferStore(t *testing.T) {
	t.Run("memory", func(t *testing.T) { transferContract(t, memory.New()); exportContract(t, memory.New()) })
	t.Run("mongo", func(t *testing.T) {
		uri := os.Getenv("CAIRN_TEST_MONGO_URI")
		if uri == "" || os.Getenv("CAIRN_TEST_MONGO_DB") != "" {
			t.Skip("CAIRN_TEST_MONGO_URI not set, or limited to one database")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_transfers_%d", time.Now().UnixNano())})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.db.Drop(ctx); _ = s.Close(ctx) }()
		transferContract(t, s)
		exportContract(t, s)
	})
}

func transferContract(t *testing.T, s store.TransferStore) {
	ctx, now := t.Context(), time.Now().UTC().Truncate(time.Millisecond)
	a := store.Transfer{ID: "a", From: "p:eu:1", To: "p:eu:2", CreatedAt: now, State: store.TransferCopying}
	if err := s.AddTransfer(ctx, a); err != nil {
		t.Fatal(err)
	}
	for _, x := range []store.Transfer{{From: "p:eu:2", To: "p:eu:3"}, {From: "p:eu:3", To: "p:eu:1"}} {
		x.ID, x.State = "b", store.TransferCopying
		if err := s.AddTransfer(ctx, x); !errors.Is(err, store.ErrConflict) {
			t.Errorf("a server used twice: %v", err)
		}
	}
	a.State, a.Access = store.TransferAccepted, "sealed"
	a.Postgres = &store.TransferPostgres{TransferDatabase: store.TransferDatabase{From: "shop", To: "new", Rows: 3}, Started: true}
	got, err := s.SaveTransfer(ctx, a)
	if kept, err := s.Transfer(ctx, "a"); err != nil || kept.Postgres == nil || *kept.Postgres != *a.Postgres || kept.Access != "sealed" {
		t.Errorf("%+v, %v", kept, err)
	}
	if err != nil || got.Rev != 1 {
		t.Fatalf("%+v, %v", got, err)
	}
	if _, err := s.SaveTransfer(ctx, a); !errors.Is(err, store.ErrConflict) {
		t.Errorf("an old copy was saved: %v", err)
	}
	for _, x := range []string{"c", "d"} { // free again, and two closed ones do not clash
		n := store.Transfer{ID: x, From: "p:eu:1", To: "p:eu:2", CreatedAt: now.Add(time.Second), State: store.TransferCopying}
		if err := s.AddTransfer(ctx, n); err != nil {
			t.Fatal(err)
		}
		n.State = store.TransferReturned
		if _, err := s.SaveTransfer(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.Transfer(ctx, "a"); err != nil || got.State != store.TransferAccepted || !got.CreatedAt.Equal(now) {
		t.Errorf("%+v, %v", got, err)
	}
	if _, err := s.Transfer(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
	if l, err := s.Transfers(ctx, 2); err != nil || len(l) != 2 || l[0].ID == "a" {
		t.Errorf("%+v, %v", l, err)
	}
}

func exportContract(t *testing.T, s store.TransferStore) {
	ctx, now := t.Context(), time.Now().UTC().Truncate(time.Millisecond)
	a := store.Export{ID: "a", Server: "p:eu:1", CreatedAt: now, State: store.ExportMaking}
	if err := s.AddExport(ctx, a); err != nil {
		t.Fatal(err)
	}
	b := store.Export{ID: "b", Server: "p:eu:1", CreatedAt: now.Add(time.Second), State: store.ExportMaking}
	if err := s.AddExport(ctx, b); !errors.Is(err, store.ErrConflict) {
		t.Errorf("twice the same server: %v", err)
	}
	a.State, a.Files, a.Bytes = store.ExportDeleted, 3, 42
	if got, err := s.SaveExport(ctx, a); err != nil || got.Rev != 1 {
		t.Fatalf("%+v, %v", got, err)
	}
	if _, err := s.SaveExport(ctx, a); !errors.Is(err, store.ErrConflict) {
		t.Errorf("saved over a newer one: %v", err)
	}
	if err := s.AddExport(ctx, b); err != nil {
		t.Errorf("the first is closed: %v", err)
	}
	if list, err := s.Exports(ctx, 10); err != nil || len(list) != 2 || list[0].ID != "b" || list[1].Bytes != 42 {
		t.Errorf("%+v, %v", list, err)
	}
	if _, err := s.Export(ctx, "c"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
}
