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
	e := store.Extension{Rights: map[string][]string{"sell": {"staff", "tech"}}, ID: "org.a.x", Version: "1.0.0", Granted: []string{"ui:page"}, GrantedAt: now, Config: map[string]string{"k": "v"},
		Packages: []store.ExtensionPackage{{Version: "1.0.0", Manifest: "{}", InstalledAt: now}}}
	saved, err := s.SaveExtension(ctx, e)
	if err != nil || saved.Rev != 1 {
		t.Fatalf("create: %+v %v", saved, err)
	}
	if got, err := s.ExtensionByID(ctx, e.ID); err != nil || len(got.Rights["sell"]) != 2 {
		t.Errorf("rights: %v, %v", got.Rights, err)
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
	if _, err := s.ExtensionObjects(ctx, e.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("objects before any: %v", err)
	}
	obj := store.ExtensionObjects{ID: e.ID, At: now, Objects: `{"servers":[]}`}
	if err := errors.Join(s.SetExtensionObjects(ctx, obj), s.SetExtensionObjects(ctx, obj)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ExtensionObjects(ctx, e.ID); err != nil || got.Objects != obj.Objects || !got.At.Equal(now) {
		t.Errorf("objects: %+v, %v", got, err)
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
	for i, ext := range []string{"org.a.x", "org.a.b", "org.a.x"} {
		p := store.Proposal{ID: fmt.Sprint("p", i), Extension: ext, Action: store.ProposeRestart, Target: "t", Reason: "r", State: store.ProposalOpen, CreatedAt: now.Add(time.Duration(i) * time.Second), ExpiresAt: now.Add(time.Hour)}
		if err := s.AddProposal(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DecideProposal(ctx, "p0", store.ProposalRefused, "keny", now); err != nil {
		t.Fatal(err)
	}
	if err := s.DecideProposal(ctx, "p0", store.ProposalDone, "bob", now); !errors.Is(err, store.ErrConflict) {
		t.Errorf("decided twice: %v", err)
	}
	if p, err := s.ProposalByID(ctx, "p0"); err != nil || p.State != store.ProposalRefused || p.DecidedBy != "keny" || !p.DecidedAt.Equal(now) || p.Now(now.Add(2*time.Hour)) != store.ProposalRefused {
		t.Errorf("decided: %+v, %v", p, err)
	}
	if err := errors.Join(s.DecideProposal(ctx, "p1", store.ProposalRunning, "keny", now), s.NoteProposal(ctx, "p1", "b-1", "full"), s.DecideProposal(ctx, "p1", store.ProposalDone, "keny", now)); err != nil {
		t.Errorf("approved, noted, then done: %v", err)
	}
	if p, err := s.ProposalByID(ctx, "p1"); err != nil || p.State != store.ProposalDone || p.Backup != "b-1" || p.Problem != "full" || p.DecidedBy != "keny" {
		t.Errorf("noted: %+v, %v", p, err)
	}
	if err := s.NoteProposalWork(ctx, "p1", "job-1"); err != nil {
		t.Error(err)
	}
	if p, err := s.ProposalByID(ctx, "p1"); err != nil || p.Work != "job-1" || p.Backup != "b-1" {
		t.Errorf("its job: %+v, %v", p, err)
	}
	if err := s.NoteProposal(ctx, "p9", "b", ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("note on an absent one: %v", err)
	}
	if _, err := s.ProposalByID(ctx, "p9"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("absent: %v", err)
	}
	if l, err := s.Proposals(ctx, "org.a.x", 10); err != nil || len(l) != 2 || l[0].ID != "p2" || l[0].Now(now) != store.ProposalOpen || l[0].Now(now.Add(2*time.Hour)) != store.ProposalExpired {
		t.Errorf("of one extension: %+v, %v", l, err)
	}
	if err := s.DecideProposal(ctx, "p2", store.ProposalRunning, "keny", now); err != nil {
		t.Error(err)
	}
	for _, state := range []string{store.ProposalRunning, store.ProposalRefused} {
		if err := s.DecideProposal(ctx, "p2", state, "bob", now); !errors.Is(err, store.ErrConflict) {
			t.Errorf("answered twice (%s): %v", state, err)
		}
	}

	if l, err := s.Proposals(ctx, "", 1); err != nil || len(l) != 1 || l[0].ID != "p2" {
		t.Errorf("newest: %+v, %v", l, err)
	}
	eventContract(t, s, now)
	if err := s.DeleteExtension(ctx, "org.a.x"); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.Proposals(ctx, "", 10); len(l) != 1 || l[0].ID != "p1" {
		t.Errorf("requests left: %+v", l)
	}
	for i, customer := range []string{"", "", "c:m:1", "c:m:1"} {
		p := store.Proposal{ID: fmt.Sprint("r", i), Extension: "org.r.x", Action: store.ProposeBackup, Target: "t", Customer: customer, State: store.ProposalRunning, CreatedAt: now.Add(-time.Minute)}
		if i%2 == 0 {
			p.Backup = fmt.Sprint("b", i)
		}
		if err := s.AddProposal(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	for customer, want := range map[string]string{"": "[b0]", "c:m:1": "[b2]", "c:m:2": "[]"} {
		if l, err := s.ProposedBackups(ctx, "org.r.x", "t", customer); err != nil || fmt.Sprint(l) != want {
			t.Errorf("backups for %q: %v, %v", customer, l, err)
		}
	}
	if l, _ := s.ProposedBackups(ctx, "org.a.x", "t", ""); len(l) != 0 {
		t.Errorf("of another extension: %v", l)
	}

	if n, err := s.CountEvents(ctx, "org.a.x", store.EventWaiting); err != nil || n != 0 {
		t.Errorf("events left: %d, %v", n, err)
	}
	if n, err := s.CountEvents(ctx, "org.a.b", store.EventWaiting); err != nil || n != 1 {
		t.Errorf("the other extension lost its events: %d, %v", n, err)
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

func eventContract(t *testing.T, s extensionStore, now time.Time) {
	ctx := t.Context()
	ev := func(ext, id string, seq int64) store.ExtensionEvent {
		return store.ExtensionEvent{Key: store.EventKey(ext, id), Extension: ext, ID: id, Type: "x.y", Body: `{"id":"` + id + `"}`, Needs: []string{"infra"},
			Seq: seq, State: store.EventWaiting, QueuedAt: now, ExpireAt: now.Add(time.Hour)}
	}
	x := "org.a.x"
	// "c" first in the queue, "a" known already the second time.
	if err := errors.Join(s.QueueEvents(ctx, nil), s.QueueEvents(ctx, []store.ExtensionEvent{ev(x, "a", 2), ev(x, "b", 3), ev(x, "c", 1), ev("org.a.b", "a", 1)}),
		s.QueueEvents(ctx, []store.ExtensionEvent{ev(x, "a", 9), ev(x, "d", 4)})); err != nil {
		t.Fatal(err)
	}
	if n, err := s.TrimEvents(ctx, x, store.EventWaiting, 3); err != nil || n != 1 {
		t.Errorf("trim: %d, %v", n, err)
	}
	if n, err := s.TrimEvents(ctx, x, store.EventWaiting, 3); err != nil || n != 0 {
		t.Errorf("trim again: %d, %v", n, err)
	}
	key := store.EventKey(x, "a")
	if err := s.TryEvent(ctx, key); err != nil {
		t.Fatal(err)
	}
	if e, err := s.NextEvent(ctx, x); err != nil || e.ID != "a" || e.Seq != 2 || e.Tries != 1 || e.Body != `{"id":"a"}` || len(e.Needs) != 1 || !e.QueuedAt.Equal(now) {
		t.Errorf("next: %+v, %v", e, err)
	}
	if err := errors.Join(s.EndEvent(ctx, key, store.EventFailed, "why", now), s.EndEvent(ctx, key, store.EventDone, "", now), s.EndEvent(ctx, "absent", store.EventDone, "", now)); err != nil {
		t.Fatal(err)
	}
	if l, err := s.ExtensionEvents(ctx, x, store.EventFailed, 10); err != nil || len(l) != 1 || l[0].Error != "why" || l[0].Body == "" || !l[0].EndedAt.Equal(now) || !l[0].ExpireAt.Equal(now.Add(store.EventFailedFor)) {
		t.Errorf("failed: %+v, %v", l, err)
	}
	if err := errors.Join(s.RetryEvent(ctx, key, 10, now), s.EndEvent(ctx, store.EventKey(x, "b"), store.EventDone, "", now)); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(s.QueueEvents(ctx, []store.ExtensionEvent{ev(x, "b", 20)})); err != nil {
		t.Fatal(err)
	}
	if l, err := s.ExtensionEvents(ctx, x, store.EventWaiting, 10); err != nil || len(l) != 2 || l[0].ID != "a" || l[0].Tries != 0 || l[0].Error != "" || !l[0].EndedAt.IsZero() || l[1].ID != "d" {
		t.Errorf("waiting: %+v, %v", l, err)
	}
	if l, err := s.ExtensionEvents(ctx, x, store.EventDone, 10); err != nil || len(l) != 1 || l[0].Body != "" {
		t.Errorf("done: %+v, %v", l, err)
	}
	if err := s.RetryEvent(ctx, key, 11, now); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("retry of one that waits: %v", err)
	}
	if err := s.DropEvent(ctx, key); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("drop of one that waits: %v", err)
	}
	if err := errors.Join(s.EndEvent(ctx, key, store.EventFailed, "", now), s.DropEvent(ctx, key)); err != nil {
		t.Error(err)
	}
	if _, err := s.NextEvent(ctx, "org.a.none"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("empty queue: %v", err)
	}
	if _, err := s.EventCursor(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("no cursor: %v", err)
	}
	if err := errors.Join(s.SetEventCursor(ctx, now.Add(-time.Hour)), s.SetEventCursor(ctx, now)); err != nil {
		t.Fatal(err)
	}
	if at, err := s.EventCursor(ctx); err != nil || !at.Equal(now) {
		t.Errorf("cursor: %v, %v", at, err)
	}
}
