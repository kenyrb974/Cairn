package extension

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/extension/sandbox"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/turn"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// Timing of the supervisor; tests shorten it.
type Timing struct {
	Poll          time.Duration // how often the decisions are read again
	Start         time.Duration // to answer initialize
	Stop          time.Duration // to answer shutdown, then again to exit
	Health        time.Duration // between two questions
	HealthTimeout time.Duration
	Watch         time.Duration // between two measures of memory and processor
	Trial         time.Duration // an update that runs this long is kept
	Backoff       time.Duration // before the first restart, then doubled
	MaxBackoff    time.Duration
	FailureWindow time.Duration // MaxFailures within it: give up
	MaxFailures   int
	CPUWindow     time.Duration
	Call          time.Duration // for a page or a widget
	Source        time.Duration // between two readings of the servers it brings
	Portal        time.Duration // between two looks at the pages of the portal
	PortalEvery   time.Duration // a page of the portal is drawn again after this
	Entries       time.Duration // between two looks at what customers sent
}

var DefaultTiming = Timing{
	Poll: 2 * time.Second, Start: 10 * time.Second, Stop: 5 * time.Second,
	Health: 15 * time.Second, HealthTimeout: 5 * time.Second, Watch: time.Second, Trial: 30 * time.Second,
	Backoff: time.Second, MaxBackoff: 5 * time.Minute, FailureWindow: 10 * time.Minute, MaxFailures: 5,
	CPUWindow: time.Minute, Call: 5 * time.Second, Source: 5 * time.Minute, Portal: 10 * time.Second, PortalEvery: 15 * time.Minute, Entries: time.Second,
}

const maxMissedHealth = 3

// Supervisor runs the enabled extensions. One per database: two would run
// each extension twice.
type Supervisor struct {
	Store   Store
	Dir     string
	Version string // of Cairn
	Secrets *secret.Box
	Alerts  *alert.Monitor
	Logf    func(format string, args ...any)
	Now     func() time.Time
	Zone    string // time zone told to the extensions
	Demo    bool
	// Portal, when set, receives the pages shown to customers.
	Portal PortalStore
	// AllowUnconfined starts extensions on a machine that cannot isolate them.
	AllowUnconfined bool
	Timing          Timing
	// Listen also receives every event of the bus (nil: nobody). It must
	// return at once.
	Listen func(...protocol.Event)

	// Act does an action of Cairn an administrator allowed in advance, by
	// its ordinary way, and returns what to note (nil: a person does them all).
	Act func(ctx context.Context, p store.Proposal) (Outcome, error)

	// Transfers tells where the copies of servers stand (nil: none are made).
	Transfers func(ctx context.Context) (protocol.Transfers, error)

	// Linker opens and closes the ways between servers (nil: it cannot).
	Linker Linker

	jobs    *jobs.Runner // see RegisterJobs
	entries turn.Keys    // customers whose form is being handled
	stale   sync.Map     // pages of customers to draw again: [extension, customer]
	reports sync.Map     // jobs under way: id -> *jobReport
	probes  sync.Map     // [extension, customer] -> *bucket
	linking sync.Map     // the same, for the links
	askGame askGame      // nil outside of the tests

	wake    chan struct{}
	initOne sync.Once
	mu      sync.Mutex
	runners map[string]*runner
	roles   map[string]map[string][]string // of the rights, by extension; replaced whole
	boxes   map[string]*mailbox            // survive restarts of the extension
	running context.Context                // of Run
	inv     inventoryCache
	pages   portalPages
}

func (s *Supervisor) init() {
	s.initOne.Do(func() {
		s.wake = make(chan struct{}, 1)
		s.runners, s.boxes = map[string]*runner{}, map[string]*mailbox{}
		if s.Now == nil {
			s.Now = time.Now
		}
		if s.Logf == nil {
			s.Logf = func(string, ...any) {}
		}
		if s.Timing == (Timing{}) {
			s.Timing = DefaultTiming
		}
		if s.Timing.Source == 0 {
			s.Timing.Source = DefaultTiming.Source
		}
		if s.Timing.Portal == 0 {
			s.Timing.Portal, s.Timing.PortalEvery = DefaultTiming.Portal, DefaultTiming.PortalEvery
		}
		if s.Timing.Entries == 0 {
			s.Timing.Entries = DefaultTiming.Entries
		}
	})
}

// Wake makes the supervisor read the decisions now.
func (s *Supervisor) Wake() {
	s.init()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Cut voids the token of a running extension: its next request is refused.
func (s *Supervisor) Cut(id string) {
	s.init()
	s.mu.Lock()
	r := s.runners[id]
	s.mu.Unlock()
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for ses := range r.others {
		ses.revoked.Store(true)
	}
	if r.ses != nil {
		r.ses.cut.Store(true)
		r.ses.revoked.Store(true)
	}
}

// Run applies the decisions until ctx ends, then stops every extension. It
// may be called again after that.
func (s *Supervisor) Run(ctx context.Context) {
	s.init()
	s.mu.Lock()
	s.running = ctx
	s.mu.Unlock()
	var bus sync.WaitGroup
	bus.Go(func() { s.watchInventory(ctx) })
	if s.Portal != nil {
		bus.Go(func() { s.watchPortal(ctx) })
		bus.Go(func() { s.watchEntries(ctx) })
	}
	t := time.NewTicker(s.Timing.Poll)
	defer t.Stop()
	for {
		s.guard("extensions", func() { s.reconcile(ctx) })
		select {
		case <-ctx.Done():
			s.mu.Lock()
			list := slices.Collect(maps.Values(s.runners))
			s.mu.Unlock()
			for _, r := range list {
				r.cancel()
			}
			for _, r := range list {
				<-r.done
			}
			s.mu.Lock()
			clear(s.runners) // a later Run starts from the decisions, not from these
			s.mu.Unlock()
			bus.Wait()
			return
		case <-t.C:
		case <-s.wake:
			s.mu.Lock()
			for _, b := range s.boxes {
				b.ring()
			}
			s.mu.Unlock()
		}
	}
}

// stopping: Cairn itself is ending.
func (s *Supervisor) stopping() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running != nil && s.running.Err() != nil
}

// guard keeps a mistake here from ending Cairn.
func (s *Supervisor) guard(what string, f func()) {
	defer func() {
		if v := recover(); v != nil {
			s.Logf("%s : erreur interne : %v", what, v)
		}
	}()
	f()
}

// runKey changes when the program must be started again.
func runKey(e store.Extension) string {
	b, _ := json.Marshal([]any{e.Version, e.Restarts, e.Granted, e.Config}) // maps are sorted
	sum := sha256.Sum256(b)
	return base64.RawStdEncoding.EncodeToString(sum[:])
}

func (s *Supervisor) reconcile(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	c, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	list, err := s.Store.Extensions(c)
	if err != nil {
		s.Logf("extensions : base illisible : %v", err)
		return
	}
	statuses, err := s.Store.ExtensionStatuses(c)
	if err != nil {
		s.Logf("extensions : base illisible : %v", err)
		return
	}
	roles := map[string]map[string][]string{} // changed without a new start
	for _, e := range list {
		roles[e.ID] = e.Rights
	}
	s.mu.Lock()
	s.roles = roles
	s.mu.Unlock()
	known := map[string]bool{}
	for _, e := range list {
		known[e.ID] = true
		want := e.Enabled && e.RevokedAt == nil
		s.mu.Lock()
		r := s.runners[e.ID]
		if r != nil && (!want || r.key != runKey(e)) {
			r.cancel()
			if !r.ended() {
				s.mu.Unlock()
				continue // looked at again when it has stopped
			}
			delete(s.runners, e.ID)
			r = nil
		}
		s.mu.Unlock()
		if r != nil {
			continue
		}
		if !want {
			state := StateDisabled
			detail := ""
			if e.RevokedAt != nil {
				detail = "accès révoqué"
			} else if e.GrantedAt.IsZero() {
				state = StateInstalled
			}
			if st := statuses[e.ID]; st.State != state || st.Detail != detail || st.Version != e.Version {
				s.setStatus(ctx, store.ExtensionStatus{ID: e.ID, State: state, Detail: detail, Version: e.Version, TaskRuns: st.TaskRuns})
			}
			continue
		}
		if wait := s.waitsFor(e, list); wait != "" {
			if st := statuses[e.ID]; st.Detail != wait || s.Now().Sub(st.SeenAt) > Stale/3 {
				s.setStatus(ctx, store.ExtensionStatus{ID: e.ID, State: StateStarting, Detail: wait, Version: e.Version, TaskRuns: st.TaskRuns})
			}
			continue
		}
		s.start(ctx, e, statuses[e.ID].TaskRuns)
	}
	s.mu.Lock()
	for id, r := range s.runners { // uninstalled
		if !known[id] {
			r.cancel()
			if r.ended() {
				delete(s.runners, id)
				delete(s.boxes, id)
			}
		}
	}
	s.mu.Unlock()
}

// waitsFor names a dependency that does not run yet.
func (s *Supervisor) waitsFor(e store.Extension, all []store.Extension) string {
	m, err := ManifestOf(e, e.Version)
	if err != nil {
		return "" // start says what is wrong
	}
	if err := checkRelations(m, all); err != nil {
		return err.Error()
	}
	for _, d := range m.Dependencies {
		if !d.Optional && s.session(d.ID) == nil { // two optional ones would wait for each other
			return "attend l'extension " + d.ID
		}
	}
	return ""
}

func (s *Supervisor) setStatus(ctx context.Context, st store.ExtensionStatus) {
	st.SeenAt = s.Now().UTC().Truncate(time.Millisecond)
	if st.Since.IsZero() {
		st.Since = st.SeenAt
	}
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.Store.SetExtensionStatus(c, st); err != nil {
		s.Logf("extension %s : état non enregistré : %v", st.ID, err)
	}
}

// session returns the running session of an extension, or nil.
func (s *Supervisor) session(id string) *session {
	s.init()
	s.mu.Lock()
	r := s.runners[id]
	s.mu.Unlock()
	if r == nil {
		return nil
	}
	if ses := r.current(); ses != nil && ses.ready.Load() && !ses.revoked.Load() {
		return ses
	}
	return nil
}

// --- one extension -----------------------------------------------------------

type runner struct {
	s      *Supervisor
	ext    store.Extension
	key    string
	cancel context.CancelFunc
	done   chan struct{}
	box    *mailbox
	log    *logFile
	// dataReady: prepareData is done for this version. Only run uses it.
	dataReady bool

	storage sync.Mutex // one write to its storage at a time, for the quotas
	asking  sync.Mutex // one proposal or job at a time, to count them

	// life ends when the extension must stop. extra counts its processes for
	// one customer, which end with it. Nil outside of the supervisor.
	life  context.Context
	extra sync.WaitGroup

	mu     sync.Mutex
	ses    *session
	others map[*session]struct{} // those for one customer
	st     store.ExtensionStatus
}

// enter ties a process for one customer to the life of the extension.
func (r *runner) enter(ctx context.Context) (context.Context, func(), error) {
	if r.life == nil {
		return ctx, func() {}, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.life.Err() != nil {
		return nil, nil, errStopping
	}
	r.extra.Add(1)
	c, cancel := context.WithCancelCause(ctx)
	unhook := context.AfterFunc(r.life, func() { cancel(errStopping) })
	return c, func() { unhook(); cancel(nil); r.extra.Done() }, nil
}

var errStopping = errors.New("l'extension s'arrête")

func (r *runner) ended() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

func (r *runner) current() *session {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ses
}

func (s *Supervisor) start(ctx context.Context, e store.Extension, taskRuns map[string]time.Time) {
	rctx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	box := s.boxes[e.ID]
	if box == nil {
		box = newMailbox(taskRuns)
		s.boxes[e.ID] = box
	}
	r := &runner{s: s, ext: e, key: runKey(e), cancel: cancel, done: make(chan struct{}), box: box, log: &logFile{path: logPath(s.Dir, e.ID)}, life: rctx}
	s.runners[e.ID] = r
	s.mu.Unlock()
	go func() {
		defer s.Wake()
		defer close(r.done)
		defer r.extra.Wait()
		defer cancel()
		s.guard("extension "+e.ID, func() { r.run(rctx) })
	}()
}

// setState publishes a state, and tells the other extensions.
func (r *runner) setState(ctx context.Context, state, detail string) {
	r.mu.Lock()
	changed := r.st.State != state
	r.st = store.ExtensionStatus{ID: r.ext.ID, State: state, Detail: cut(detail, 500), Version: r.ext.Version,
		Since: r.s.Now().UTC().Truncate(time.Millisecond), Failures: r.st.Failures, Confinement: r.st.Confinement}
	r.mu.Unlock()
	r.publish(ctx)
	if !changed {
		return
	}
	r.s.Logf("extension %s : %s %s", r.ext.ID, state, detail)
	r.log.add(r.s.Now(), "cairn", strings.TrimSpace(state+" "+detail))
	typ := map[string]string{StateRunning: protocol.EventExtensionStarted, StateDisabled: protocol.EventExtensionStopped, StateFailed: protocol.EventExtensionFailed}[state]
	if typ != "" && !r.s.stopping() { // every extension stops with Cairn: no news
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := r.s.Publish(c, newEvent(typ, r.ext.ID, "cairn", r.s.Now(), map[string]string{"extension": r.ext.ID, "version": r.ext.Version})); err != nil {
			r.s.Logf("extension %s : %s non annoncé : %v", r.ext.ID, typ, err)
		}
	}
}

// publish writes the status, a sign of life included.
func (r *runner) publish(ctx context.Context) {
	r.mu.Lock()
	st := r.st
	r.mu.Unlock()
	st.TaskRuns = r.box.taskRuns()
	r.s.setStatus(ctx, st)
}

// finalError is a failure that trying again would not change.
type finalError struct {
	state string
	err   error
}

func (e *finalError) Error() string { return e.err.Error() }

func final(err error) error { return &finalError{StateFailed, err} }

// run starts the extension again when it falls, less and less quickly,
// then gives up.
func (r *runner) run(ctx context.Context) {
	t := r.s.Timing
	var failures []time.Time
	var last error
	backoff := t.Backoff
	for {
		state := StateStarting
		if r.ext.Trial {
			state = StateUpdating
		}
		r.setState(ctx, state, "")
		began := r.s.Now()
		err := r.once(ctx)
		if ctx.Err() != nil {
			r.extra.Wait() // uninstalling waits for this state
			r.setState(ctx, StateDisabled, r.stopReason())
			return
		}
		now := r.s.Now()
		r.log.add(now, "cairn", "arrêt imprévu : "+err.Error())
		if r.ext.Trial && r.rollBack(ctx, err) {
			return
		}
		var fe *finalError
		if errors.As(err, &fe) {
			if last != nil { // what came first may explain it
				err = fmt.Errorf("%w. Panne précédente : %v", err, last)
			}
			r.setState(ctx, fe.state, err.Error())
			r.alert(ctx, err)
			return
		}
		last = err
		if now.Sub(began) > t.FailureWindow {
			backoff = t.Backoff
		}
		failures = append(slices.DeleteFunc(failures, func(at time.Time) bool { return now.Sub(at) > t.FailureWindow }), now)
		r.mu.Lock()
		r.st.Failures = len(failures)
		r.mu.Unlock()
		if len(failures) >= t.MaxFailures {
			r.setState(ctx, StateFailed, fmt.Sprintf("%d pannes en peu de temps, Cairn ne la relance plus. La dernière : %v", len(failures), err))
			r.alert(ctx, err)
			return
		}
		r.setState(ctx, StateStarting, fmt.Sprintf("relance dans %s. Dernière panne : %v", backoff, err))
		wait := time.NewTimer(backoff)
		beat := time.NewTicker(Stale / 3)
		for waiting := true; waiting; {
			select {
			case <-ctx.Done():
				waiting = false
			case <-wait.C:
				waiting = false
			case <-beat.C:
				r.publish(ctx)
			}
		}
		wait.Stop()
		beat.Stop()
		backoff = min(2*backoff, t.MaxBackoff)
	}
}

func (r *runner) stopReason() string {
	if ses := r.current(); ses != nil && ses.cut.Load() {
		return "accès révoqué"
	}
	return ""
}

func (r *runner) alert(ctx context.Context, err error) {
	m, merr := ManifestOf(r.ext, r.ext.Version)
	name := r.ext.ID
	if merr == nil {
		name = m.Name
	}
	r.s.Alerts.Extension(ctx, name, "arrêtée après une panne", []string{err.Error()}, false)
}

// rollBack undoes an update that does not work. False when there is
// nothing to go back to.
func (r *runner) rollBack(ctx context.Context, cause error) bool {
	failed := r.ext.Version
	e, err := change(ctx, r.s.Store, r.ext.ID, func(e *store.Extension) error {
		if !e.Trial || e.Version != failed {
			return errors.New("changed meanwhile")
		}
		e.RestoreData = e.RestoreData || hasSnapshot(r.s.Dir, *e)
		return rollback(e)
	})
	if err != nil {
		return false
	}
	detail := fmt.Sprintf("la version %s ne marche pas (%v) : retour à la version %s", failed, cause, e.Version)
	r.log.add(r.s.Now(), "cairn", detail)
	r.s.Logf("extension %s : %s", r.ext.ID, detail)
	if err := r.s.Store.AppendAudit(context.WithoutCancel(ctx), store.AuditEvent{Time: r.s.Now().UTC(), Actor: "cairn:extensions", Action: "extension.rollback",
		Target: "extension:" + r.ext.ID, Step: store.StepDone, OpID: "ext-auto-" + r.s.Now().UTC().Format("20060102T150405.000"), Detail: cut(detail, 400)}); err != nil {
		r.s.Logf("extension %s : journal d'audit : %v", r.ext.ID, err)
	}
	r.s.Alerts.Extension(ctx, r.ext.ID, "mise à jour annulée", []string{detail}, false)
	r.setState(ctx, StateUpdating, detail)
	return true
}

// once starts the program and stays with it until it ends. It never
// returns nil unless ctx ended.
func (r *runner) once(ctx context.Context) error {
	if !r.dataReady {
		if err := r.s.prepareData(ctx, r.ext); err != nil {
			return fmt.Errorf("copie de ses données : %w", err)
		}
		r.dataReady = true
	}
	ses, end, err := r.launch(ctx, r.ext, "", false)
	if err != nil {
		return err
	}
	defer end()
	ses.ready.Store(true)
	r.setState(ctx, StateRunning, "")
	r.s.Wake() // others may wait for it
	return ses.serve(ctx)
}

// portalPerm: all that a process drawing the page of one customer keeps.
// Anything else could show what belongs to others. With PermEntries, the
// storage it sees is only that of this customer.
func portalPerm(p string, granted []string) bool {
	return p == PermPortal || p == PermEntries || p == PermRequests || strings.HasPrefix(p, netPrefix) || (p == PermPropose || p == PermProbe || p == PermServerLink) && slices.Contains(granted, PermEntries)
}

// launch checks the package, starts the program and introduces it. The
// function it returns kills it and waits. A portal process is one more, for one
// customer; so is the one of a command.
func (r *runner) launch(ctx context.Context, e store.Extension, customer string, command bool) (*session, func(), error) {
	s, t := r.s, r.s.Timing
	pkg, ok := Package(e, e.Version)
	if !ok {
		return nil, nil, final(fmt.Errorf("la version %s n'est pas installée", e.Version))
	}
	m, err := ParseManifest([]byte(pkg.Manifest))
	if err == nil {
		err = m.Compatible(s.Version)
	}
	if errors.Is(err, ErrIncompatible) {
		return nil, nil, &finalError{StateIncompatible, err}
	}
	if err != nil {
		return nil, nil, final(err)
	}
	granted := slices.DeleteFunc(slices.Clone(m.Permissions), func(p string) bool {
		return !slices.Contains(e.Granted, p) || customer != "" && !portalPerm(p, e.Granted) || command && !commandPerm(p)
	})
	config, err := openConfig(m, e, s.Secrets)
	if err != nil {
		return nil, nil, final(err)
	}
	dir, err := filepath.Abs(packageDir(s.Dir, e.ID, e.Version))
	if err != nil {
		return nil, nil, final(err)
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return nil, nil, final(fmt.Errorf("programmes introuvables : %w", err))
	}
	digest, err := treeDigest(dir)
	if err != nil {
		return nil, nil, final(fmt.Errorf("programmes illisibles : %w", err))
	}
	if digest != pkg.TreeSHA256 {
		return nil, nil, final(errors.New("ses fichiers ont changé depuis l'installation : réinstalle-la"))
	}
	spec := sandbox.Spec{Path: filepath.Join(dir, filepath.FromSlash(m.Command())), Dir: dir, MemoryBytes: m.MemoryBytes(), Unconfined: s.AllowUnconfined,
		Env: []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "HOME=/nonexistent", "TZ=" + s.Zone,
			"PYTHONDONTWRITEBYTECODE=1", "PYTHONUNBUFFERED=1", "NODE_OPTIONS=" + nodeOptions, fmt.Sprintf("GOMEMLIMIT=%d", m.MemoryBytes()*9/10)}}
	if in := m.Runtime.Interpreter; in != "" {
		path, read, err := sandbox.Interpreter(in)
		if err != nil {
			return nil, nil, final(err)
		}
		spec.Args, spec.Path, spec.ReadPaths = []string{spec.Path}, path, read
	}
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	proc, err := sandbox.Start(spec)
	if errors.Is(err, sandbox.ErrNotConfined) {
		return nil, nil, final(err)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("lancement impossible : %w", err)
	}
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		proc.Kill()
		return nil, nil, err
	}
	plain := base64.RawURLEncoding.EncodeToString(token)
	ses := &session{r: r, m: m, proc: proc, customer: customer, granted: granted, config: config, tokenHash: sha256.Sum256([]byte(plain)),
		alerts: newBucket(alertRate, alertBurst), events: newBucket(publishRate, publishBurst), hooks: newBucket(hookRate, hookBurst), starts: newBucket(jobRate, jobBurst),
		notices: newBucket(noticeRate, noticeBurst)}
	if customer == "" {
		r.mu.Lock()
		r.ses = ses
		r.st.Confinement = string(proc.Level)
		r.mu.Unlock()
	} else {
		r.mu.Lock()
		if r.others == nil {
			r.others = map[*session]struct{}{}
		}
		r.others[ses] = struct{}{}
		if r.ses != nil && r.ses.cut.Load() { // while it was starting
			ses.revoked.Store(true)
		}
		r.mu.Unlock()
	}

	var streams sync.WaitGroup
	streams.Go(func() { r.log.copyFrom(proc.Stderr, s.Now) })
	// The connection outlives ctx: stopping needs it.
	noisy := newBucket(5, 50)
	ses.conn = newConn(context.WithoutCancel(ctx), proc.Stdin, proc.Stdout, s.Now, ses.handle, func(line string) {
		if noisy.take(s.Now()) {
			r.log.add(s.Now(), "cairn", "ligne ignorée sur la sortie standard : "+line)
		}
	})
	stop := func() {
		ses.ready.Store(false)
		ses.revoked.Store(true) // the token dies with the program
		r.mu.Lock()
		delete(r.others, ses)
		r.mu.Unlock()
		proc.Kill()
		<-proc.Done()
		ses.conn.cancel(errClosed)
		_ = proc.Stdin.Close()
		streams.Wait()
		_ = proc.Stdout.Close()
		_ = proc.Stderr.Close()
	}
	ok = false
	defer func() {
		if !ok {
			stop()
		}
	}()

	ictx, cancel := context.WithTimeout(ctx, t.Start)
	var hello protocol.InitializeResult
	err = ses.conn.call(ictx, protocol.MethodInitialize, protocol.InitializeParams{APIVersion: protocol.Version, CairnVersion: s.Version,
		ExtensionID: e.ID, Version: e.Version, Token: plain, Permissions: granted, Config: config, TimeZone: s.Zone, Demo: s.Demo, Portal: customer != "", Command: command}, &hello)
	cancel()
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if err != nil {
		return nil, nil, ses.explain(fmt.Errorf("démarrage : %w", err))
	}
	if hello.APIVersion != protocol.Version {
		return nil, nil, &finalError{StateIncompatible, fmt.Errorf("%w : elle a répondu avec le protocole %q", ErrIncompatible, hello.APIVersion)}
	}
	ok = true
	return ses, stop, nil
}
