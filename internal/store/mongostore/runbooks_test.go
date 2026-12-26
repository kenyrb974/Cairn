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

func TestRunbookStore(t *testing.T) {
	t.Run("memory", func(t *testing.T) { runbookContract(t, memory.New()) })
	t.Run("mongo", func(t *testing.T) {
		uri := os.Getenv("CAIRN_TEST_MONGO_URI")
		if uri == "" || os.Getenv("CAIRN_TEST_MONGO_DB") != "" {
			t.Skip("CAIRN_TEST_MONGO_URI not set, or limited to one database")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_runbooks_%d", time.Now().UnixNano())})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.db.Drop(ctx); _ = s.Close(ctx) }()
		runbookContract(t, s)
	})
}

func runbookContract(t *testing.T, s store.RunbookStore) {
	ctx, now := t.Context(), time.Now().UTC().Truncate(time.Millisecond)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	step := store.RunbookStep{Text: "Regarder", Link: "/logs"}
	r := store.Runbook{ID: "b", Title: "B", Codes: []string{"D01"}, Steps: []store.RunbookStep{step}, UpdatedAt: now}
	must(s.SaveRunbook(ctx, r))
	must(s.SaveRunbook(ctx, store.Runbook{ID: "a", Title: "A"}))
	if err := s.SaveRunbook(ctx, r); !errors.Is(err, store.ErrConflict) {
		t.Errorf("created twice: %v", err)
	}
	r.Rev, r.Title = 1, "B2"
	must(s.SaveRunbook(ctx, r))
	if err := s.SaveRunbook(ctx, r); !errors.Is(err, store.ErrConflict) {
		t.Errorf("an old copy replaced a newer one: %v", err)
	}
	list, err := s.Runbooks(ctx)
	must(err)
	if len(list) != 2 || list[0].ID != "a" || list[1].Title != "B2" || list[1].Rev != 2 || list[1].Steps[0] != step {
		t.Fatalf("%+v", list)
	}

	must(s.SaveRunbookUse(ctx, store.RunbookUse{ID: "1", Runbook: "b", StartedAt: now, Steps: []store.UseStep{{RunbookStep: step}}}))
	must(s.SaveRunbookUse(ctx, store.RunbookUse{ID: "2", Runbook: "b", StartedAt: now.Add(time.Second)}))
	u, err := s.RunbookUse(ctx, "1")
	must(err)
	u.Steps[0].State, u.Steps[0].At = store.UseDone, &now
	must(s.SaveRunbookUse(ctx, u))
	if err := s.SaveRunbookUse(ctx, u); !errors.Is(err, store.ErrConflict) {
		t.Errorf("an old use replaced a newer one: %v", err)
	}

	must(s.SaveRunbookUse(ctx, store.RunbookUse{ID: "3", Runbook: "b", Rule: "r", StartedAt: now.Add(2 * time.Second)}))
	if u, err = s.OpenRunbookUse(ctx, "r", "b"); err != nil || u.ID != "3" {
		t.Fatalf("opened by a rule: %v %+v", err, u)
	}
	u.EndedAt = &now
	must(s.SaveRunbookUse(ctx, u))
	if _, err = s.OpenRunbookUse(ctx, "r", "b"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("ended, and still open: %v", err)
	}

	must(s.DeleteRunbook(ctx, "b"))
	if err := s.DeleteRunbook(ctx, "b"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleted twice: %v", err)
	}
	if _, err := s.RunbookByID(ctx, "b"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("read after the deletion: %v", err)
	}
	uses, err := s.RunbookUses(ctx, 10)
	must(err)
	if len(uses) != 3 || uses[0].ID != "3" || uses[2].Left() != 0 || uses[2].Steps[0].RunbookStep != step || !uses[2].Steps[0].At.Equal(now) {
		t.Errorf("%+v", uses)
	}
	if one, err := s.RunbookUses(ctx, 1); err != nil || len(one) != 1 {
		t.Errorf("limit: %v %+v", err, one)
	}
}
