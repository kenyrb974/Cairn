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
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/drift"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// The event bus lives in this process: events come from comparing each
// saved inventory with the one before, and go to a queue per extension.
// No broker: one Cairn, a few extensions.

const (
	eventSchema     = 1
	maxQueue        = 1000 // events waiting for one extension; the oldest go first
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

// Publish hands events to Listen, and to the extensions that asked for them.
func (s *Supervisor) Publish(events ...protocol.Event) {
	s.init()
	if s.Listen != nil {
		s.Listen(events...)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, r := range s.runners {
		m, err := ManifestOf(r.ext, r.ext.Version)
		if err != nil || r.ended() {
			continue
		}
		for _, e := range events {
			if strings.HasPrefix(e.Type, "extension.") && strings.Contains(string(e.Data), `"extension":"`+id+`"`) {
				continue // about itself
			}
			if wantsEvent(m, r.ext.Granted, e.Type) {
				r.box.push(e)
			}
		}
	}
}

// watchInventory publishes what changed each time an inventory is saved,
// by this process or another (`cairn inventory -save`, `cairn tasks serve`).
func (s *Supervisor) watchInventory(ctx context.Context) {
	var last *core.Inventory
	t := time.NewTicker(s.Timing.Poll)
	defer t.Stop()
	for {
		s.guard("événements", func() {
			c, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			at, err := s.Store.InventoryTime(c)
			if err != nil {
				if !errors.Is(err, store.ErrNotFound) && ctx.Err() == nil {
					s.Logf("événements : %v", err)
				}
				return
			}
			if last != nil && last.CollectedAt.Truncate(time.Millisecond).Equal(at.Truncate(time.Millisecond)) {
				return
			}
			inv, err := s.inventorySince(c, 0)
			if err != nil {
				s.Logf("événements : %v", err)
				return
			}
			if last != nil {
				s.Publish(Diff(last, inv)...)
			}
			last = inv
		})
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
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

// mailbox holds what waits for one extension. It survives a crash of the
// extension, not a stop of Cairn.
type mailbox struct {
	mu      sync.Mutex
	queue   []protocol.Event
	dropped int
	runs    map[string]time.Time
	bell    chan struct{}
}

func newMailbox(runs map[string]time.Time) *mailbox {
	m := &mailbox{bell: make(chan struct{}, 1), runs: map[string]time.Time{}}
	maps.Copy(m.runs, runs)
	return m
}

func (b *mailbox) push(e protocol.Event) {
	b.mu.Lock()
	if !slices.ContainsFunc(b.queue, func(q protocol.Event) bool { return q.ID == e.ID }) {
		b.queue = append(b.queue, e)
		if len(b.queue) > maxQueue {
			b.queue = b.queue[1:]
			b.dropped++
		}
	}
	b.mu.Unlock()
	select {
	case b.bell <- struct{}{}:
	default:
	}
}

func (b *mailbox) head() (e protocol.Event, dropped int, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.queue) == 0 {
		return e, 0, false
	}
	dropped, b.dropped = b.dropped, 0
	return b.queue[0], dropped, true
}

func (b *mailbox) remove(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.queue = slices.DeleteFunc(b.queue, func(e protocol.Event) bool { return e.ID == id })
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

// deliver sends the events one by one, in order. An event that keeps
// failing is given up so that the next ones arrive.
func (b *mailbox) deliver(ctx context.Context, ses *session) {
	log := func(line string) { ses.r.log.add(ses.r.s.Now(), "cairn", line) }
	tries := 0
	for {
		e, dropped, ok := b.head()
		if !ok {
			select {
			case <-ctx.Done():
				return
			case <-b.bell:
			}
			continue
		}
		if dropped > 0 {
			log(itoa(dropped) + " événements perdus : elle les traite trop lentement")
		}
		c, cancel := context.WithTimeout(ctx, eventTimeout)
		err := ses.conn.call(c, protocol.MethodEvent, e, nil)
		cancel()
		if ctx.Err() != nil {
			return // still in the queue for the next session
		}
		if err == nil {
			b.remove(e.ID)
			tries = 0
			continue
		}
		if tries++; tries >= eventTries {
			log("événement " + e.Type + " abandonné après " + itoa(tries) + " essais : " + err.Error())
			b.remove(e.ID)
			tries = 0
			continue
		}
		if !pause(ctx, ses.r.s.Timing.Backoff<<(2*(tries-1))) { // 1, 4, 16 s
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
