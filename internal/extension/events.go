package extension

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/drift"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// Events come from comparing each saved inventory with the one before, and
// go to a queue per extension, in the store: a stop of Cairn loses none.
// No broker: one Cairn at work, a few extensions.

const (
	eventSchema     = 1
	maxQueue        = 1000 // events waiting for one extension; the oldest go first
	maxFailed       = 200  // set aside for one extension, the oldest go first
	maxPerInventory = 1000 // beyond, inventory.updated tells to read the list again
	eventTries      = 4
	eventTimeout    = 10 * time.Second
)

// newEvent makes an event whose id depends on what happened, not on when
// it was noticed: the same fact seen twice has the same id.
func newEvent(typ, subject, source string, at time.Time, data any) protocol.Event {
	raw, _ := json.Marshal(data)
	at = at.UTC().Truncate(time.Millisecond)
	sum := sha256.Sum256([]byte(typ + "\x00" + subject + "\x00" + at.Format(time.RFC3339Nano)))
	return protocol.Event{ID: hex.EncodeToString(sum[:16]), Type: typ, Time: at, Source: source, SchemaVersion: eventSchema, Data: raw}
}

// eventPerm is the area an event talks about. An extension only receives
// the events of areas it may read.
func eventPerm(typ string) string {
	switch prefix, _, _ := strings.Cut(typ, "."); prefix {
	case "server", "node", "backup":
		return PermInfra
	case "service":
		return PermCustomers
	case "source":
		return PermSources
	case "drift":
		return PermIssues
	case "portal":
		return PermEntries
	}
	return "" // inventory.updated (counts only), extension.*
}

func wantsEvent(m *Manifest, granted []string, typ string) bool {
	if !slices.Contains(m.Events, typ) || !slices.Contains(granted, PermEvents) {
		return false
	}
	p := eventPerm(typ)
	return p == "" || slices.Contains(granted, p)
}

// Publish queues events for the extensions that asked for them, then hands
// them to Listen. After an error, the same events can be published again:
// those already queued are recognized.
func (s *Supervisor) Publish(ctx context.Context, events ...protocol.Event) error {
	s.init()
	list, err := s.Store.Extensions(ctx)
	if err != nil {
		return err
	}
	var out []store.ExtensionEvent
	for _, x := range list {
		m := receives(x)
		if m == nil {
			continue
		}
		for _, e := range events {
			if strings.HasPrefix(e.Type, "extension.") && strings.Contains(string(e.Data), `"extension":"`+x.ID+`"`) {
				continue // about itself
			}
			if wantsEvent(m, x.Granted, e.Type) {
				out = append(out, s.envelope(x.ID, e, nil))
			}
		}
	}
	if err := s.queue(ctx, out); err != nil {
		return err
	}
	if s.Listen != nil {
		s.Listen(events...)
	}
	return nil
}

// receives returns the manifest of an extension that is on, else nil. One
// that is down for now still gets its events later.
func receives(x store.Extension) *Manifest {
	if !x.Enabled || x.RevokedAt != nil {
		return nil
	}
	m, err := ManifestOf(x, x.Version)
	if err != nil {
		return nil
	}
	return m
}

func (s *Supervisor) envelope(ext string, e protocol.Event, needs []string) store.ExtensionEvent {
	raw, _ := json.Marshal(e)
	now := s.Now().UTC().Truncate(time.Millisecond)
	return store.ExtensionEvent{Key: store.EventKey(ext, e.ID), Extension: ext, ID: e.ID, Type: e.Type, Body: string(raw), Needs: needs,
		Seq: nextSeq(now), State: store.EventWaiting, QueuedAt: now, ExpireAt: store.EventExpiry(store.EventWaiting, now)}
}

var lastSeq atomic.Int64

// nextSeq grows at each call, and from one start of Cairn to the next.
func nextSeq(now time.Time) int64 {
	for {
		last := lastSeq.Load()
		if n := max(now.UnixMicro(), last+1); lastSeq.CompareAndSwap(last, n) {
			return n
		}
	}
}

// queue saves events, then wakes the extensions they are for.
func (s *Supervisor) queue(ctx context.Context, list []store.ExtensionEvent) error {
	if len(list) == 0 {
		return nil
	}
	if err := s.Store.QueueEvents(ctx, list); err != nil {
		return err
	}
	to := map[string]bool{}
	for _, e := range list {
		to[e.Extension] = true
	}
	for id := range to {
		n, err := s.Store.TrimEvents(ctx, id, store.EventWaiting, maxQueue)
		if err != nil {
			s.Logf("extension %s : file d'événements : %v", id, err) // tried again with the next ones
		}
		if n > 0 {
			s.note(id, itoa(n)+" événements perdus : elle les traite trop lentement, ou ne tourne plus")
		}
		s.mu.Lock()
		b := s.boxes[id]
		s.mu.Unlock()
		if b != nil {
			b.ring()
		}
	}
	return nil
}

// note writes in the journal of an extension.
func (s *Supervisor) note(id, line string) {
	s.mu.Lock()
	r := s.runners[id]
	s.mu.Unlock()
	if r != nil {
		r.log.add(s.Now(), "cairn", line)
		return
	}
	s.Logf("extension %s : %s", id, line)
}

// watchInventory publishes what changed each time an inventory is saved,
// by this process or another (`cairn inventory -save`, `cairn tasks serve`).
// It keeps in the store which one it announced last: what changed while
// Cairn was stopped, or could not write, is announced afterwards.
func (s *Supervisor) watchInventory(ctx context.Context) {
	var last *core.Inventory
	saved := false // last is the cursor in the store
	told := ""
	t := time.NewTicker(s.Timing.Poll)
	defer t.Stop()
	for {
		s.guard("événements", func() {
			c, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			err := func() error {
				at, err := s.Store.InventoryTime(c)
				if errors.Is(err, store.ErrNotFound) {
					return nil
				}
				if err != nil {
					return err
				}
				if last == nil {
					if last, err = s.announced(c); err != nil {
						return err
					}
					saved = last != nil
				}
				if last == nil || !sameTime(last.CollectedAt, at) {
					inv, err := s.inventorySince(c, 0)
					if err != nil {
						return err
					}
					if last != nil {
						if err := s.Publish(c, Diff(last, inv)...); err != nil {
							return err // the same events, with the same ids, next time
						}
					}
					last, saved = inv, false
				}
				if !saved {
					if err := s.Store.SetEventCursor(c, last.CollectedAt); err != nil {
						return err
					}
					saved = true
				}
				return nil
			}()
			switch {
			case err == nil:
				told = ""
			case ctx.Err() == nil && err.Error() != told:
				told = err.Error()
				s.Logf("événements : %v", err)
			}
		})
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func sameTime(a, b time.Time) bool {
	return a.Truncate(time.Millisecond).Equal(b.Truncate(time.Millisecond))
}

// announced returns the inventory whose changes were announced last, nil
// when there is none or when it is too old to be news.
func (s *Supervisor) announced(ctx context.Context) (*core.Inventory, error) {
	at, err := s.Store.EventCursor(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	h, ok := s.Store.(store.InventoryHistory)
	if !ok || s.Now().Sub(at) > store.EventWaitingFor {
		return nil, nil
	}
	inv, err := h.InventoryAt(ctx, at)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !sameTime(inv.CollectedAt, at) {
		return nil, nil // no longer kept: comparing with another would repeat old news
	}
	return inv, nil
}

// Diff lists what happened between two inventories. What belongs to a
// source that did not answer is left out: its objects did not disappear.
func Diff(old, now *core.Inventory) []protocol.Event {
	at := now.CollectedAt
	var out []protocol.Event
	counts := map[string]int{}
	add := func(typ, subject, source string, data any) {
		counts[typ]++
		if len(out) < maxPerInventory {
			out = append(out, newEvent(typ, subject, source, at, data))
		}
	}

	wasOK, isOK := map[string]bool{}, map[string]bool{}
	for _, s := range old.Sources {
		wasOK[s.Name] = s.OK
	}
	errs := map[string]string{}
	for _, e := range now.Errors {
		errs[e.Source] = e.Err
	}
	for _, s := range now.Sources {
		isOK[s.Name] = s.OK
		was, known := wasOK[s.Name]
		d := protocol.Source{Name: s.Name, Type: s.System, Kind: string(s.Kind), OK: s.OK, Error: errs[s.Name]}
		switch {
		case !s.OK && (was || !known):
			add(protocol.EventSourceUnreachable, s.Name, s.Name, d)
		case s.OK && known && !was:
			add(protocol.EventSourceRecovered, s.Name, s.Name, d)
		}
	}
	// Both sides must have answered for an absence to mean something.
	both := func(r core.SourceRef) bool { return wasOK[r.Instance] && isOK[r.Instance] }

	servers := byRef(old.Servers, func(s core.Server) core.SourceRef { return s.Ref })
	for _, s := range now.Servers {
		k := s.Ref.String()
		was, ok := servers[k]
		delete(servers, k)
		if !both(s.Ref) {
			continue
		}
		if a, b := serverOf(was), serverOf(s); !ok {
			add(protocol.EventServerCreated, k, s.Ref.Instance, b)
		} else if !sameJSON(a, b) {
			add(protocol.EventServerUpdated, k, s.Ref.Instance, map[string]any{"before": a, "after": b})
		}
	}
	for _, k := range slices.Sorted(maps.Keys(servers)) {
		if s := servers[k]; both(s.Ref) {
			add(protocol.EventServerDeleted, k, s.Ref.Instance, serverOf(s))
		}
	}

	nodes := byRef(old.Nodes, func(n core.Node) core.SourceRef { return n.Ref })
	for _, n := range now.Nodes {
		was, ok := nodes[n.Ref.String()]
		if !ok || !both(n.Ref) {
			continue
		}
		switch {
		case n.Status == "offline" && was.Status != "offline":
			add(protocol.EventNodeUnavailable, n.Ref.String(), n.Ref.Instance, nodeOf(n))
		case n.Status != "offline" && was.Status == "offline":
			add(protocol.EventNodeRecovered, n.Ref.String(), n.Ref.Instance, nodeOf(n))
		}
	}

	services := byRef(old.Services, func(s core.Service) core.SourceRef { return s.Ref })
	for _, s := range now.Services {
		was, ok := services[s.Ref.String()]
		if !ok || !both(s.Ref) || was.Status == s.Status {
			continue
		}
		switch {
		case s.Status == core.StatusSuspended:
			add(protocol.EventServiceSuspended, s.Ref.String(), s.Ref.Instance, serviceOf(s))
		case s.Status == core.StatusActive && was.Status == core.StatusSuspended:
			add(protocol.EventServiceReactivated, s.Ref.String(), s.Ref.Instance, serviceOf(s))
		}
	}

	backups := byRef(old.Backups, func(b core.Backup) core.SourceRef { return b.Ref })
	for _, b := range now.Backups {
		was, ok := backups[b.Ref.String()]
		if !both(b.Ref) {
			continue
		}
		switch {
		case b.Failed() && (!ok || !was.Failed()):
			add(protocol.EventBackupFailed, b.Ref.String(), b.Ref.Instance, backupOf(b))
		case !b.Failed() && b.Status == core.BackupOK && (!ok || was.Status != core.BackupOK):
			add(protocol.EventBackupCompleted, b.Ref.String(), b.Ref.Instance, backupOf(b))
		}
	}

	// Anomalies are only compared when every source answered both times:
	// a missing source hides some and invents others.
	if len(old.Errors) == 0 && len(now.Errors) == 0 {
		was := map[string]protocol.Issue{}
		for _, f := range drift.Analyze(old).Findings {
			i := issueOf(f)
			was[driftKey(f, i)] = i
		}
		for _, f := range drift.Analyze(now).Findings {
			i := issueOf(f)
			k := driftKey(f, i)
			if _, ok := was[k]; !ok {
				add(protocol.EventDriftDetected, k, "cairn", i)
			}
			delete(was, k)
		}
		for _, k := range slices.Sorted(maps.Keys(was)) {
			add(protocol.EventDriftResolved, k, "cairn", was[k])
		}
	}

	return append(out, newEvent(protocol.EventInventoryUpdated, "", "cairn", at, map[string]any{
		"collected_at": at, "servers": len(now.Servers), "services": len(now.Services), "nodes": len(now.Nodes),
		"changes": counts, "truncated": sum(counts) > maxPerInventory,
	}))
}

// driftKey identifies an anomaly by what it is about: its message may hold
// an age that changes each time.
func driftKey(f drift.Finding, i protocol.Issue) string {
	k := f.Code + "\x00" + f.Source
	for _, r := range []*core.SourceRef{f.Service, f.Server, f.DNS, f.Node, f.Backup} {
		if r != nil {
			k += "\x00" + r.String()
		}
	}
	if f.Address != "" {
		k += "\x00" + f.Address
	}
	if f.Disk != "" {
		k += "\x00" + f.Disk
	}
	if i.Target == "" && f.Source == "" {
		k += "\x00" + f.Message
	}
	return k
}

func sum(m map[string]int) (n int) {
	for _, v := range m {
		n += v
	}
	return
}

func byRef[T any](list []T, ref func(T) core.SourceRef) map[string]T {
	out := make(map[string]T, len(list))
	for _, x := range list {
		out[ref(x).String()] = x
	}
	return out
}

func sameJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// --- mailbox -------------------------------------------------------------------

// mailbox delivers to one extension what waits for it in the store.
type mailbox struct {
	mu   sync.Mutex
	runs map[string]time.Time // of the tasks
	bell chan struct{}
}

func newMailbox(runs map[string]time.Time) *mailbox {
	m := &mailbox{bell: make(chan struct{}, 1), runs: map[string]time.Time{}}
	maps.Copy(m.runs, runs)
	return m
}

func (b *mailbox) ring() {
	select {
	case b.bell <- struct{}{}:
	default:
	}
}

func (b *mailbox) taskRuns() map[string]time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	return maps.Clone(b.runs)
}

func pause(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// deliver sends the events one by one, in order. One that keeps failing,
// or that takes the extension down each time, is set aside so that the
// next ones arrive.
func (b *mailbox) deliver(ctx context.Context, ses *session) {
	s, id := ses.r.s, ses.r.ext.ID
	log := func(line string) { ses.r.log.add(s.Now(), "cairn", line) }
	idle := 5 * s.Timing.Poll // the bell tells sooner, except from another process
	broken := false
	// store repeats what the store refused: forgetting that an event was
	// handled would send it again.
	stored := func(f func(context.Context) error) bool {
		for {
			c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			err := f(c)
			cancel()
			if err == nil {
				broken = false
				return true
			}
			if !broken {
				broken = true
				log("file d'événements : " + err.Error())
			}
			if !pause(ctx, idle) {
				return false
			}
		}
	}
	end := func(e store.ExtensionEvent, state, reason string) bool {
		return stored(func(c context.Context) error {
			return s.Store.EndEvent(c, e.Key, state, reason, s.Now().UTC().Truncate(time.Millisecond))
		})
	}
	setAside := func(e store.ExtensionEvent, reason string) bool {
		log("événement " + e.Type + " mis de côté après " + itoa(e.Tries) + " essais : " + reason)
		return end(e, store.EventFailed, cut(reason, 400)) &&
			stored(func(c context.Context) error {
				_, err := s.Store.TrimEvents(c, id, store.EventFailed, maxFailed)
				return err
			})
	}
	for ctx.Err() == nil {
		var e store.ExtensionEvent
		found := false
		if !stored(func(c context.Context) (err error) {
			e, err = s.Store.NextEvent(c, id)
			if found = err == nil; errors.Is(err, store.ErrNotFound) {
				err = nil
			}
			return err
		}) {
			return
		}
		if !found {
			t := time.NewTimer(idle)
			select {
			case <-ctx.Done():
			case <-b.bell:
			case <-t.C:
			}
			t.Stop()
			continue
		}
		var ev protocol.Event
		if err := json.Unmarshal([]byte(e.Body), &ev); err != nil {
			setAside(e, "illisible : "+err.Error())
			continue
		}
		// The rights may have changed while it waited.
		if !wantsEvent(ses.m, ses.granted, e.Type) || len(Missing(e.Needs, ConsolePerms(ses.granted))) > 0 {
			end(e, store.EventDone, "")
			continue
		}
		if e.Tries >= eventTries {
			setAside(e, "l'extension ou Cairn s'est arrêté à chaque fois pendant son traitement")
			continue
		}
		if !stored(func(c context.Context) error { return s.Store.TryEvent(c, e.Key) }) {
			return
		}
		e.Tries++
		ev.Attempt = e.Tries
		c, cancel := context.WithTimeout(ctx, eventTimeout)
		err := ses.conn.call(c, protocol.MethodEvent, ev, nil)
		cancel()
		switch {
		case err == nil:
			end(e, store.EventDone, "")
		case ctx.Err() != nil:
			return // it stays in the queue for the next session
		case e.Tries >= eventTries:
			setAside(e, err.Error())
		case !pause(ctx, s.Timing.Backoff<<(2*(e.Tries-1))): // 1, 4, 16 s
			return
		}
	}
}

const taskTimeout = 5 * time.Minute

// runTasks calls the declared tasks at their interval, one at a time. The
// first run comes at once when the last one is older than the interval.
func (b *mailbox) runTasks(ctx context.Context, ses *session) {
	if len(ses.m.Tasks) == 0 || !ses.can(PermTasks) {
		return
	}
	now := ses.r.s.Now
	for {
		var next TaskDecl
		var at time.Time
		for _, t := range ses.m.Tasks {
			every, _ := time.ParseDuration(t.Every) // checked with the manifest
			b.mu.Lock()
			due := b.runs[t.Name].Add(every)
			b.mu.Unlock()
			if next.Name == "" || due.Before(at) {
				next, at = t, due
			}
		}
		if wait := at.Sub(now()); wait > 0 && !pause(ctx, wait) || ctx.Err() != nil {
			return
		}
		b.mu.Lock()
		b.runs[next.Name] = now().UTC().Truncate(time.Millisecond)
		b.mu.Unlock()
		c, cancel := context.WithTimeout(ctx, taskTimeout)
		err := ses.conn.call(c, protocol.MethodTask, protocol.TaskParams{Name: next.Name}, nil)
		cancel()
		if err != nil && ctx.Err() == nil {
			ses.r.log.add(now(), "cairn", "tâche "+next.Name+" : échec : "+err.Error())
		}
	}
}
