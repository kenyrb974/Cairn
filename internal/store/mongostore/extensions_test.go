package mongostore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

type extensionStore interface {
	store.Store
	store.ExtensionStore
}

// TestExtensionStore: MongoDB and the memory store used by the other tests
// must behave alike.
func TestExtensionStore(t *testing.T) {
	t.Run("memory", func(t *testing.T) { extensionContract(t, memory.New()) })
	t.Run("mongo", func(t *testing.T) {
		uri := os.Getenv("CAIRN_TEST_MONGO_URI")
		if uri == "" || os.Getenv("CAIRN_TEST_MONGO_DB") != "" {
			t.Skip("CAIRN_TEST_MONGO_URI not set, or limited to one database")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_ext_%d", time.Now().UnixNano())})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.db.Drop(ctx); _ = s.Close(ctx) }()
		extensionContract(t, s)
	})
}

func extensionContract(t *testing.T, s extensionStore) {
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Millisecond)
	if _, err := s.ExtensionByID(ctx, "org.a.x"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("absent: %v", err)
	}
	e := store.Extension{ID: "org.a.x", Version: "1.0.0", Granted: []string{"ui:page"}, GrantedAt: now, Config: map[string]string{"k": "v"},
		Packages: []store.ExtensionPackage{{Version: "1.0.0", Manifest: "{}", InstalledAt: now}}}
	saved, err := s.SaveExtension(ctx, e)
	if err != nil || saved.Rev != 1 {
		t.Fatalf("create: %+v %v", saved, err)
	}
	if _, err := s.SaveExtension(ctx, e); !errors.Is(err, store.ErrConflict) {
		t.Errorf("created twice: %v", err)
	}
	saved.Enabled = true
	if saved, err = s.SaveExtension(ctx, saved); err != nil || saved.Rev != 2 {
		t.Fatalf("save: %+v %v", saved, err)
	}
	stale := saved
	stale.Rev = 1
	if _, err := s.SaveExtension(ctx, stale); !errors.Is(err, store.ErrConflict) {
		t.Errorf("stale save: %v", err)
	}
	got, err := s.ExtensionByID(ctx, e.ID)
	if err != nil || !got.Enabled || !got.GrantedAt.Equal(now) || got.Config["k"] != "v" || got.Packages[0].Manifest != "{}" || got.RevokedAt != nil {
		t.Errorf("read: %+v %v", got, err)
	}
	if _, err := s.SaveExtension(ctx, store.Extension{ID: "org.a.b"}); err != nil {
		t.Fatal(err)
	}
	if list, err := s.Extensions(ctx); err != nil || len(list) != 2 || list[0].ID != "org.a.b" || !list[0].GrantedAt.IsZero() {
		t.Errorf("list: %+v %v", list, err)
	}

	st := store.ExtensionStatus{ID: e.ID, State: "running", SeenAt: now, Since: now, CPUPercent: 1.5, TaskRuns: map[string]time.Time{"t": now}}
	if err := errors.Join(s.SetExtensionStatus(ctx, st), s.SetExtensionStatus(ctx, st)); err != nil {
		t.Fatal(err)
	}
	if all, err := s.ExtensionStatuses(ctx); err != nil || all[e.ID].State != "running" || !all[e.ID].TaskRuns["t"].Equal(now) {
		t.Errorf("statuses: %+v %v", all, err)
	}

	set := func(id, k, v string, max int) error { return s.SetExtensionData(ctx, id, k, json.RawMessage(v), max) }
	if err := errors.Join(set("org.a.x", "a.b", `{"n":1}`, 100), set("org.a.x", "a_b", `2`, 100), set("org.a.x", "axb", `2`, 100), set("org.a.b", "a.b", `"other"`, 100)); err != nil {
		t.Fatal(err)
	}
	if v, err := s.ExtensionData(ctx, "org.a.x", "a.b"); err != nil || string(v) != `{"n":1}` {
		t.Errorf("get: %s %v", v, err)
	}
	if _, err := s.ExtensionData(ctx, "org.a.b", "a_b"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another extension's key: %v", err)
	}
	if keys, err := s.ExtensionKeys(ctx, "org.a.x", "a.", 10); err != nil || !slices.Equal(keys, []string{"a.b"}) { // "." is not a wildcard
		t.Errorf("prefix: %v %v", keys, err)
	}
	if keys, err := s.ExtensionKeys(ctx, "org.a.x", "", 2); err != nil || len(keys) != 2 {
		t.Errorf("limit: %v %v", keys, err)
	}
	if err := set("org.a.x", "big", `"`+strings.Repeat("x", 90)+`"`, 100); !errors.Is(err, store.ErrQuota) {
		t.Errorf("quota: %v", err)
	}
	if err := set("org.a.x", "a.b", `"`+strings.Repeat("x", 80)+`"`, 100); err != nil { // replaces, does not add
		t.Errorf("replace within the quota: %v", err)
	}
	if err := errors.Join(s.DeleteExtensionData(ctx, "org.a.x", "a_b"), s.DeleteExtensionData(ctx, "org.a.x", "a_b")); err != nil {
		t.Error(err)
	}
	if err := s.DeleteExtension(ctx, "org.a.x"); err != nil {
		t.Fatal(err)
	}
	if keys, _ := s.ExtensionKeys(ctx, "org.a.x", "", 10); len(keys) != 0 {
		t.Errorf("data left: %v", keys)
	}
	if _, err := s.ExtensionData(ctx, "org.a.b", "a.b"); err != nil {
		t.Errorf("the other extension lost its data: %v", err)
	}

	if _, err := s.InventoryTime(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("no inventory: %v", err)
	}
	if err := s.SaveInventory(ctx, &core.Inventory{CollectedAt: now}); err != nil {
		t.Fatal(err)
	}
	if at, err := s.InventoryTime(ctx); err != nil || !at.Equal(now) {
		t.Errorf("inventory time: %v %v", at, err)
	}
}
