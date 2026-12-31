package automate

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

const (
	maxEvents   = 5000 // waiting; the oldest go first
	maxPerHour  = 12   // messages of one rule
	maxTries    = 5    // of one message, see tryAfter
	maxLate     = time.Hour
	maxLines    = 12 // in a message; channels cut long ones
	maxRunLines = 50 // in the history
	storeTime   = 30 * time.Second
)

// Message is what a channel receives.
type Message struct {
	Title    string
	Lines    []string
	Resolved bool
}

// Engine applies the rules. One per installation: it runs in `cairn web`.
type Engine struct {
	Store Store
	// Inventory is the last one saved; store.ErrNotFound without any.
	Inventory func(context.Context) (*core.Inventory, error)
	// Samples gives the last readings of the machines (nil: nothing
	// measures them, and the triggers that need it are not offered).
	Samples func(context.Context) ([]Sample, error)
	// Metrics are the values that Samples can give.
	Metrics []string
	// Channels names the alert channels that work; Send writes to one.
	Channels func() []string
	Send     func(ctx context.Context, channel string, m Message) error
	// Open opens the runbook of a rule, or finds the one it opened that
	// nobody ended yet (nil: rules only send messages).
	Open func(ctx context.Context, r Rule, lines []string) (use, title string, err error)
	// Actions does the steps that act (nil: they are not offered).
	Actions Actions
	// Issue puts the code of an anomaly in plain words (nil: the raw message).
	Issue func(code string) string
	Loc   *time.Location
	Now   func() time.Time
	Logf  func(format string, args ...any)
	Every time.Duration // between two passes; default 1 min

	once    sync.Once
	wake    chan struct{}
	mu      sync.Mutex // queue, dropped
	queue   []protocol.Event
	dropped int

	pass    sync.Mutex // what follows, held during a pass
	started time.Time
	inv     *core.Inventory
	stale   bool // inv must be read again
	memory  map[string]Memory
	outbox  []Run
	sent    map[string][]time.Time // by rule, the last hour
}

func (e *Engine) issue(code string) string {
	if e.Issue == nil {
		return ""
	}
	return e.Issue(code)
}

func (e *Engine) init() {
	e.once.Do(func() {
		e.wake = make(chan struct{}, 1)
		if e.Now == nil {
			e.Now = time.Now
		}
		if e.Logf == nil {
			e.Logf = func(string, ...any) {}
		}
		if e.Loc == nil {
			e.Loc = time.UTC
		}
		if e.Every == 0 {
			e.Every = time.Minute
		}
		if e.Channels == nil {
			e.Channels = func() []string { return nil }
		}
		e.stale, e.sent = true, map[string][]time.Time{}
	})
}

// Offered reports whether a trigger can work here.
func (e *Engine) Offered(t Trigger) bool {
	return t.Metric == "" || e.Samples != nil && (t.Metric == anyMetric || slices.Contains(e.Metrics, t.Metric))
}

// Wake asks for a pass now: a rule changed.
func (e *Engine) Wake() {
	e.init()
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// Publish receives the events of the bus. It never waits.
func (e *Engine) Publish(events ...protocol.Event) {
	e.init()
	e.mu.Lock()
	e.queue = append(e.queue, events...)
	if n := len(e.queue) - maxEvents; n > 0 {
		e.queue = slices.Clone(e.queue[n:])
		e.dropped += n
	}
	e.mu.Unlock()
	e.Wake()
}

// Run applies the rules until ctx ends. What was being sent is sent again
// at the next start.
func (e *Engine) Run(ctx context.Context) {
	e.init()
	t := time.NewTicker(e.Every)
	defer t.Stop()
	for {
		e.Pass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-e.wake:
		}
	}
}

// Pass looks once at everything.
func (e *Engine) Pass(ctx context.Context) {
	e.init()
	e.pass.Lock()
	defer e.pass.Unlock()
	defer func() {
		if v := recover(); v != nil {
			e.Logf("automatisations : erreur interne : %v\n%s", v, debug.Stack())
		}
	}()
	if err := e.look(ctx); err != nil && ctx.Err() == nil {
		e.Logf("automatisations : %v", err)
	}
	e.deliver(ctx)
}

func (e *Engine) look(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, storeTime)
	defer cancel()
	now := e.Now()
	if e.memory == nil { // first pass
		list, err := e.Store.AutomationMemory(ctx)
		if err != nil {
			return err
		}
		waiting, err := e.Store.AutomationRuns(ctx, "", Pending, 200)
		if err != nil {
			return err
		}
		slices.Reverse(waiting) // oldest first
		e.memory, e.outbox, e.started = map[string]Memory{}, waiting, now
		for _, m := range list {
			e.memory[m.Rule] = m
		}
	}
	rules, err := e.Store.AutomationRules(ctx)
	if err != nil {
		return err // the events stay in the queue
	}
	e.mu.Lock()
	events, dropped := e.queue, e.dropped
	e.queue, e.dropped = nil, 0
	e.mu.Unlock()
	if dropped > 0 {
		e.Logf("automatisations : %d événements perdus, il y en avait trop", dropped)
	}
	if slices.ContainsFunc(events, func(ev protocol.Event) bool { return ev.Type == protocol.EventInventoryUpdated }) {
		e.stale = true
	}
	var errs []error
	if e.stale {
		inv, err := e.Inventory(ctx)
		if err == nil || errors.Is(err, store.ErrNotFound) {
			e.inv, e.stale = inv, false
		} else {
			errs = append(errs, err)
		}
	}
	var samples []Sample
	measured := e.Samples != nil
	if measured && slices.ContainsFunc(rules, func(r Rule) bool { t, _ := TriggerByID(r.Trigger); return r.Mode != Off && t.Metric != "" }) {
		if samples, err = e.Samples(ctx); err != nil {
			errs, measured = append(errs, err), false
		}
	}
	name, w := Names(e.inv), world{e.inv, samples, now, now.In(e.Loc)}
	for i := range rules {
		r := &rules[i]
		t, ok := TriggerByID(r.Trigger)
		if !ok || r.Mode == Off || t.Metric != "" && !measured {
			continue
		}
		if t.Event {
			errs = append(errs, e.onEvents(ctx, r, events, name, w))
			continue
		}
		if t.Metric == anyMetric && now.Sub(e.started) < silentAfter {
			continue // Cairn itself was away: the machines get time to report
		}
		if t.Metric == "" && e.inv == nil {
			continue
		}
		errs = append(errs, e.onState(ctx, r, t, w))
	}
	errs = append(errs, e.advance(ctx, rules, w))
	return errors.Join(errs...)
}

func (e *Engine) onEvents(ctx context.Context, r *Rule, events []protocol.Event, name func(string) string, w world) error {
	now := w.now
	if !r.allowed(now.In(e.Loc)) {
		return nil
	}
	var seen, then, other []noticed
	for _, ev := range events {
		if l, ref, ok := r.matches(ev, name, e.issue); ok {
			seen = append(seen, noticed{ref, l})
		}
	}
	for _, n := range seen {
		if r.holds(w, "", n.line, len(seen)) {
			then = append(then, n)
		} else if len(r.Else) > 0 {
			other = append(other, n)
		}
	}
	return e.tell(ctx, r, then, other, now)
}

func (e *Engine) onState(ctx context.Context, r *Rule, t Trigger, at world) error {
	now := at.now
	list, lost := facts(r, t, at.inv, at.samples, now)
	many := concerned(list)
	key := r.watchKey()
	old := map[string]Watch{}
	if m := e.memory[r.ID]; m.Key == key {
		for _, w := range m.Watches {
			old[w.Ref] = w.Watch
		}
	}
	next := map[string]Watch{}
	for ref, w := range old {
		if lost(ref) {
			next[ref] = w
		}
	}
	allowed := r.allowed(now.In(e.Loc))
	lasting := time.Duration(r.Minutes) * time.Minute
	var still, over []string
	var fresh, other []noticed
	for _, f := range list {
		w, known := old[f.ref]
		w.Name = f.name
		if f.old || known && !f.at.After(w.Last) {
			next[f.ref] = w
			continue
		}
		if f.measured && known && f.at.Sub(w.Last) > maxAge {
			// Nobody knows what happened in between.
			w.Clear = time.Time{}
			if w.Told.IsZero() {
				w.Since = time.Time{}
			}
		}
		w.Last = f.at
		if f.on {
			w.Clear = time.Time{}
			if w.Since.IsZero() {
				w.Since = f.at
			}
			held := f.at.Sub(w.Since)
			line := f.name + " : " + f.value
			if held >= time.Minute {
				line += ", depuis " + since(held)
			}
			switch {
			case !allowed: // looked at again at the next pass
			case !r.holds(at, f.ref, f.name, many):
				if len(r.Else) > 0 && w.Told.IsZero() && held >= lasting {
					w.Told, w.Else = now, true // the branch is chosen once
					other = append(other, noticed{f.ref, line})
				}
			case w.Told.IsZero() && held >= lasting:
				w.Told = now
				fresh = append(fresh, noticed{f.ref, line})
			case w.Else: // its steps are done, no message was sent
			case !w.Told.IsZero() && r.Repeat > 0 && now.Sub(w.Told) >= time.Duration(r.Repeat)*time.Hour:
				w.Told = now
				still = append(still, line)
			}
		} else if w.Told.IsZero() {
			w.Since = time.Time{}
		} else {
			if w.Clear.IsZero() {
				w.Clear = f.at
			}
			if allowed && f.at.Sub(w.Clear) >= lasting {
				if !w.Else {
					over = append(over, f.name+" : "+f.value)
				}
				w.Since, w.Clear, w.Told, w.Else = time.Time{}, time.Time{}, time.Time{}, false
			}
		}
		next[f.ref] = w
	}
	if !r.Resolved {
		over = nil
	}
	// Before the memory too: a flow already open is not opened twice.
	if err := e.tell(ctx, r, fresh, other, now); err != nil {
		return err
	}
	for _, run := range []Run{{Lines: still, Reminder: true}, {Lines: over, Over: true}} {
		if len(run.Lines) == 0 {
			continue
		}
		// Written before the memory: a stop in between repeats a message
		// rather than losing it.
		if err := e.record(ctx, r, run, now); err != nil {
			return err
		}
	}
	m := Memory{Rule: r.ID, Key: key}
	for _, ref := range slices.Sorted(maps.Keys(next)) {
		m.Watches = append(m.Watches, Watched{Ref: ref, Watch: next[ref]})
	}
	if e.memory[r.ID].Key != key || !sameMemory(old, next) {
		if err := e.Store.SaveAutomationMemory(ctx, m); err != nil {
			e.Logf("automatisations : mémoire non enregistrée : %v", err)
		}
	}
	e.memory[r.ID] = m
	return nil
}

// tell starts the steps for what was just noticed, and sends the message.
func (e *Engine) tell(ctx context.Context, r *Rule, then, other []noticed, now time.Time) error {
	said, err := e.start(ctx, r, then, false, now)
	if err != nil {
		return err
	}
	if len(then) > 0 {
		var lines []string
		for _, n := range then {
			lines = append(lines, n.line)
		}
		run := Run{Lines: lines, Said: said}
		if err := e.record(ctx, r, run, now); err != nil {
			return err
		}
	}
	if said, err = e.start(ctx, r, other, true, now); err != nil || len(said) == 0 {
		return err
	}
	return e.record(ctx, r, Run{Lines: said, Step: true}, now)
}

// sameMemory ignores the time of the last reading, which changes at each
// pass and is not worth a write.
func sameMemory(a, b map[string]Watch) bool {
	return maps.EqualFunc(a, b, func(x, y Watch) bool {
		return x.Since.Equal(y.Since) && x.Clear.Equal(y.Clear) && x.Told.Equal(y.Told)
	})
}

// record writes what a rule noticed, and queues its message.
func (e *Engine) record(ctx context.Context, r *Rule, run Run, now time.Time) error {
	var id [12]byte
	rand.Read(id[:])
	run.ID, run.Rule, run.RuleName, run.Trigger, run.At = hex.EncodeToString(id[:]), r.ID, r.Name, r.Trigger, now.UTC().Truncate(time.Millisecond)
	if n := len(run.Lines); n > maxRunLines {
		run.Lines = append(slices.Clone(run.Lines[:maxRunLines]), fmt.Sprintf("… et %d autre(s)", n-maxRunLines))
	}
	if !run.Over && !run.Step {
		run.Note = r.Note
	}
	recent := slices.DeleteFunc(e.sent[r.ID], func(t time.Time) bool { return now.Sub(t) >= time.Hour })
	e.sent[r.ID] = recent
	switch {
	case r.Mode == Observe:
		run.Status = Observed
	case len(recent) >= maxPerHour:
		run.Status = Held
	default:
		run.Status, run.Left = Pending, slices.Clone(r.Channels)
		if len(run.Left) == 0 {
			run.Left = e.Channels()
		}
		if len(run.Left) == 0 {
			run.Status = Failed
		}
	}
	if r.Runbook != "" && e.Open != nil && r.Mode == On && !run.Over && !run.Reminder && !run.Step {
		// Opened first: a stop in between finds it again at the next pass.
		var err error
		if run.Use, run.Runbook, err = e.Open(ctx, *r, run.Lines); err != nil {
			// The message matters more than the runbook.
			run.Use, run.Runbook = "", ""
			e.Logf("automatisation « %s » : procédure non ouverte : %v", r.Name, err)
		}
	}
	if err := e.Store.SaveAutomationRun(ctx, run); err != nil {
		return fmt.Errorf("historique non enregistré : %w", err)
	}
	if run.Status == Pending {
		e.sent[r.ID] = append(recent, now)
		e.outbox = append(e.outbox, run)
	}
	return nil
}

// Message is the text of a run.
func (r *Run) Message() Message {
	m := Message{Title: r.RuleName, Lines: slices.Clone(r.Lines), Resolved: r.Over}
	if r.Over {
		m.Title += " : retour à la normale"
	} else if r.Reminder {
		m.Title += " : toujours en cours"
	}
	if n := len(m.Lines); n > maxLines {
		m.Lines = append(m.Lines[:maxLines], fmt.Sprintf("… et %d autre(s)", n-maxLines))
	}
	m.Lines = append(m.Lines, r.Said...)
	if r.Note != "" {
		m.Lines = append(m.Lines, "À faire : "+r.Note)
	}
	if r.Runbook != "" {
		m.Lines = append(m.Lines, "Procédure à suivre dans Cairn : "+r.Runbook)
	}
	return m
}

// tryAfter spaces the tries of one message, within maxLate.
var tryAfter = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute}

// deliver sends the queued messages. A channel that fails is tried again
// at the next passes, without the channels that already have the message.
func (e *Engine) deliver(ctx context.Context) {
	broken := map[string]bool{} // not worth another wait in this pass
	var keep []Run
	for _, run := range e.outbox {
		if ctx.Err() != nil {
			keep = append(keep, run)
			continue
		}
		if e.Now().Before(run.NextTry) {
			keep = append(keep, run)
			continue
		}
		late, tried := e.Now().Sub(run.At) > maxLate, false
		var left []string
		for _, ch := range run.Left {
			if late || broken[ch] || ctx.Err() != nil {
				left = append(left, ch)
				continue
			}
			tried = true
			if err := e.Send(ctx, ch, run.Message()); err != nil {
				e.Logf("automatisation « %s » : message non envoyé sur %s : %v", run.RuleName, ch, err)
				broken[ch] = true
				left = append(left, ch)
				continue
			}
			run.SentTo = append(run.SentTo, ch)
		}
		if !tried && !late { // only channels that just failed for another message
			keep = append(keep, run)
			continue
		}
		if ctx.Err() == nil && tried {
			run.Tries++
			run.NextTry = e.Now().Add(tryAfter[min(run.Tries, len(tryAfter))-1])
		}
		run.Left = left
		switch {
		case len(left) == 0:
			run.Status = Sent
		case late || run.Tries >= maxTries:
			if run.Status = Failed; len(run.SentTo) > 0 {
				run.Status = Partial
			}
		}
		// What was sent must be known even when Cairn is stopping.
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		if err := e.Store.SaveAutomationRun(c, run); err != nil {
			e.Logf("automatisations : historique non enregistré : %v", err)
		}
		cancel()
		if run.Status == Pending {
			keep = append(keep, run)
		}
	}
	e.outbox = keep
}
