package extension

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

func listens(types ...string) func(*Manifest) { return func(m *Manifest) { m.Events = types } }

func withServer(at time.Time, id string) *core.Inventory {
	inv := sampleInventory(at)
	inv.Servers = append(inv.Servers, core.Server{Ref: core.SourceRef{System: "pterodactyl", Instance: "eu", ID: id}, Name: "server-" + id})
	return inv
}

func (b *bench) save(inv *core.Inventory) {
	b.t.Helper()
	if err := b.st.SaveInventory(b.t.Context(), inv); err != nil {
		b.t.Fatal(err)
	}
}

// eventually waits for something that is not a state.
func (b *bench) eventually(what string, ok func() bool) {
	b.t.Helper()
	b.wait(probeID, what, func(store.ExtensionStatus) bool { return ok() })
}

func (b *bench) events(state string) []store.ExtensionEvent {
	b.t.Helper()
	list, err := b.st.ExtensionEvents(context.Background(), probeID, state, 1000)
	if err != nil {
		b.t.Fatal(err)
	}
	return list
}

func (b *bench) data(key string) string {
	v, _ := b.st.ExtensionData(context.Background(), probeID, key)
	return string(v)
}

func (b *bench) cursorAt(at time.Time) func() bool {
	return func() bool { c, err := b.st.EventCursor(context.Background()); return err == nil && sameTime(c, at) }
}

// TestEventsSurviveCairn: what waits when Cairn stops arrives after, and
// what changed meanwhile is announced.
func TestEventsSurviveCairn(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	start := time.Now().Add(-time.Hour)
	b.save(sampleInventory(start))
	b.running("", perms(PermEvents, PermInfra), listens(protocol.EventServerCreated, protocol.EventServerDeleted))
	b.eventually("the first inventory", b.cursorAt(start))
	b.stop()

	// One event queued just before the stop, one change during it.
	x, err := b.st.ExtensionByID(t.Context(), probeID)
	if err != nil {
		t.Fatal(err)
	}
	queued := newEvent(protocol.EventServerDeleted, "old", "eu", start, map[string]string{"name": "old"})
	if err := b.st.QueueEvents(t.Context(), []store.ExtensionEvent{b.sup.envelope(x.ID, queued, nil)}); err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	b.save(withServer(at, "2"))
	b.boot(fast)
	b.eventually("both events", func() bool { return b.data("event:server.created") != "" && b.data("event:server.deleted") != "" })
	b.eventually("the end of both", func() bool { return len(b.events(store.EventDone)) == 2 && b.cursorAt(at)() })
	for _, e := range b.events(store.EventDone) {
		if e.Body != "" {
			t.Error("the content of a handled event is kept")
		}
	}

	// The same comparison made again, as after a cut before the cursor was saved.
	b.stop()
	if err := b.st.SetEventCursor(t.Context(), start); err != nil {
		t.Fatal(err)
	}
	b.boot(fast)
	b.eventually("the cursor", b.cursorAt(at))
	b.waitState(probeID, StateRunning)
	time.Sleep(5 * fast.Poll)
	if got := b.data("tries"); got != "2" || len(b.events(store.EventDone)) != 2 {
		t.Errorf("received again: %s deliveries", got)
	}
}

func TestCursorTooOld(t *testing.T) {
	t.Parallel()
	b := newBench(t, fast)
	b.stop()
	now := time.Now()
	old, gone := now.Add(-store.EventWaitingFor-time.Hour), now.Add(-time.Hour)
	b.save(sampleInventory(old))
	for name, c := range map[string]struct {
		at   time.Time
		want bool
	}{"too old": {old, false}, "no longer kept": {gone, false}, "after the last": {now, false}} {
		if err := b.st.SetEventCursor(t.Context(), c.at); err != nil {
			t.Fatal(err)
		}
		if inv, err := b.sup.announced(t.Context()); err != nil || (inv != nil) != c.want {
			t.Errorf("%s: %v, %v", name, inv, err)
		}
	}
	b.save(sampleInventory(gone))
	if err := b.st.SetEventCursor(t.Context(), gone); err != nil {
		t.Fatal(err)
	}
	if inv, err := b.sup.announced(t.Context()); err != nil || inv == nil {
		t.Errorf("recent: %v, %v", inv, err)
	}
}

// TestPoisonEvent: an event that takes the extension down each time ends up
// set aside, and the next one arrives.
func TestPoisonEvent(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	timing := fast
	timing.MaxFailures = 6
	b := newBench(t, timing)
	start := time.Now().Add(-time.Hour)
	b.save(sampleInventory(start))
	b.running("poison", perms(PermEvents, PermInfra), listens(protocol.EventServerCreated, protocol.EventInventoryUpdated))
	b.eventually("the first inventory", b.cursorAt(start))
	b.save(withServer(time.Now(), "2"))
	b.eventually("the next event", func() bool { return b.data("event:inventory.updated") != "" })
	failed := b.events(store.EventFailed)
	if len(failed) != 1 || failed[0].Type != protocol.EventServerCreated || failed[0].Tries != eventTries {
		t.Errorf("set aside: %+v", failed)
	}
	if st := b.waitState(probeID, StateRunning); st.State != StateRunning {
		t.Errorf("state: %+v", st)
	}
}

func TestFailedEventsAreSentAgain(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	start := time.Now().Add(-time.Hour)
	b.save(sampleInventory(start))
	b.running("refuse", perms(PermEvents, PermInfra), listens(protocol.EventServerCreated))
	b.eventually("the first inventory", b.cursorAt(start))
	inv := withServer(time.Now(), "2")
	inv.Servers = append(inv.Servers, withServer(time.Now(), "3").Servers[1])
	b.save(inv)
	b.eventually("both failures", func() bool { return len(b.events(store.EventFailed)) == 2 })
	failed := b.events(store.EventFailed)
	if failed[0].Error == "" || failed[0].Body == "" {
		t.Errorf("not enough to try again: %+v", failed[0])
	}
	if n, err := b.a.DropEvents(t.Context(), "keny", probeID, failed[0].ID); err != nil || n != 1 {
		t.Fatalf("drop: %d, %v", n, err)
	}
	if err := b.st.SetExtensionData(t.Context(), probeID, "fixed", json.RawMessage("true"), 1000); err != nil {
		t.Fatal(err)
	}
	if n, err := b.a.RetryEvents(t.Context(), "keny", probeID, ""); err != nil || n != 1 {
		t.Fatalf("retry: %d, %v", n, err)
	}
	b.eventually("the event", func() bool { return b.data("event:server.created") != "" })
	var e protocol.Event
	if err := json.Unmarshal([]byte(b.data("event:server.created")), &e); err != nil || e.ID != failed[1].ID || e.Attempt != 1 {
		t.Errorf("%+v, %v", e, err)
	}
	if _, err := b.a.RetryEvents(t.Context(), "keny", probeID, ""); err == nil {
		t.Error("nothing left, yet no error")
	}
	if _, err := b.a.RetryEvents(t.Context(), "keny", "org.cairn.none", ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown extension: %v", err)
	}
	audit, err := b.st.ListAudit(t.Context(), store.AuditFilter{})
	if err != nil || !slices.ContainsFunc(audit, func(a store.AuditEvent) bool { return a.Action == "extension.events.retry" && a.Step == store.StepDone }) {
		t.Errorf("not in the audit log: %v", err)
	}
}

// TestEventAfterRightsChanged: rights are looked at when the event is
// delivered, not only when it was queued.
func TestEventAfterRightsChanged(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	const topic = "org.cairn.other:paid"
	b.running("", perms(PermEvents, PermInfra), listens(topic, protocol.EventInventoryUpdated))
	secret := newEvent(topic, "1", "org.cairn.other", time.Now(), 1)
	plain := newEvent(protocol.EventInventoryUpdated, "2", "cairn", time.Now(), 1)
	service := newEvent(protocol.EventServiceSuspended, "3", "main", time.Now(), 1)
	list := []store.ExtensionEvent{b.sup.envelope(probeID, secret, []string{store.PermCustomers}), b.sup.envelope(probeID, service, nil), b.sup.envelope(probeID, plain, nil)}
	if err := b.sup.queue(t.Context(), list); err != nil {
		t.Fatal(err)
	}
	b.eventually("the last event", func() bool { return b.data("event:inventory.updated") != "" })
	if b.data("event:"+topic) != "" || b.data("event:service.suspended") != "" {
		t.Error("received what it may not read")
	}
}

// refusing is a store that cannot write events for a while.
type refusing struct {
	Store
	store.InventoryHistory
	broken bool
}

func (r *refusing) QueueEvents(ctx context.Context, l []store.ExtensionEvent) error {
	if r.broken {
		return errors.New("no database")
	}
	return r.Store.QueueEvents(ctx, l)
}

func TestQueueRefused(t *testing.T) {
	t.Parallel()
	b := newBench(t, fast)
	b.stop()
	m := probeManifest(perms(PermEvents, PermInfra), listens(protocol.EventServerCreated))
	if _, err := b.st.SaveExtension(t.Context(), store.Extension{ID: probeID, Version: m.Version, Enabled: true, Granted: m.Permissions,
		Packages: []store.ExtensionPackage{{Version: m.Version, Manifest: string(manifestJSON(t, m))}}}); err != nil {
		t.Fatal(err)
	}
	st := &refusing{Store: b.st, InventoryHistory: b.st, broken: true}
	heard := 0
	s := &Supervisor{Store: st, Dir: b.a.Dir, Logf: t.Logf, Listen: func(e ...protocol.Event) { heard += len(e) }}
	events := Diff(sampleInventory(time.Now().Add(-time.Hour)), withServer(time.Now(), "2"))
	if err := s.Publish(t.Context(), events...); err == nil || heard != 0 {
		t.Errorf("a refusal is not told: %v, heard %d", err, heard)
	}
	st.broken = false
	for range 2 {
		if err := s.Publish(t.Context(), events...); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(b.events(store.EventWaiting)); n != 1 {
		t.Errorf("%d waiting", n)
	}
	var many []store.ExtensionEvent
	for i := range maxQueue + 5 {
		many = append(many, s.envelope(probeID, newEvent(protocol.EventServerCreated, itoa(i), "eu", time.Now(), i), nil))
	}
	if err := s.queue(t.Context(), many); err != nil {
		t.Fatal(err)
	}
	if l := b.events(store.EventWaiting); len(l) != maxQueue || l[0].ID != many[len(many)-1].ID {
		t.Errorf("%d waiting", len(l))
	}
}
