// Package jobs runs the long works in the background, step by step: several
// at once when they belong to different pools or a pool allows it, never two
// on the same thing. The state is in the store: a page can follow a job, cancel
// it or resume it, from any console of the same database.
//
// A step that ended well is never run again. The others are, when a person
// resumes the job, or by themselves after a stop of Cairn if the kind
// allows it: such a step must be harmless to run twice.
package jobs

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/turn"
)

const (
	StepTimeout = 30 * time.Minute
	pollEvery   = 5 * time.Second // jobs added by another console
	saveEvery   = time.Second
	saveAgain   = 5 * time.Second // the end of a job, when the store does not answer
	watchEvery  = 2 * time.Second // someone canceled
	maxCuts     = 3               // a job that crashes Cairn must not do it forever
	maxNote     = 500
	maxOpen     = 50               // waiting or running, for one person or extension
	maxRunning  = 6                // in all
	ageStep     = 10 * time.Minute // waiting that long is worth one level of priority
)

// Step is one part of a job.
type Step struct {
	Key   string // stays the same from one run to the next
	Label string
	About string // a name shown next to the label
	// Required: the steps after it make no sense if it failed.
	Required bool
	// Alone: it touches no connected system, so it does not hold Lock.
	Alone bool
	// Timeout replaces StepTimeout.
	Timeout time.Duration
	Run     func(ctx context.Context, p *Progress) error
}

// Kind is a sort of job.
type Kind struct {
	Name  string
	Label string
	Perm  string // to see it; its write form to start, cancel or resume it
	// AutoResume: after a stop of Cairn, what was not done is run again
	// without asking.
	AutoResume bool
	// Pool is the group whose jobs share a limit: see Runner.Limits.
	Pool string
	// Priority: the highest goes first, then the oldest. Waiting raises it,
	// so that nothing waits forever.
	Priority int
	// Uses names what the job works on, such as a server. It waits until
	// nothing else uses it, and keeps it until its end.
	Uses func(ctx context.Context, j store.Job) ([]string, error)
	// Plan gives the steps, at each run: they may share what they read.
	Plan func(ctx context.Context, j store.Job) ([]Step, error)
}

// Runner does the jobs of a store.
type Runner struct {
	Store store.JobStore
	// Lock is shared with the actions and the tasks. It is held for one
	// step at a time, so that a long job lets an action through.
	Lock turn.Lock
	Keys *turn.Keys // reserves what the jobs use, shared with the actions
	// Limits tells how many jobs of each pool run at once; 1 when absent.
	Limits func() map[string]int
	Now    func() time.Time
	Logf   func(string, ...any)

	mu    sync.Mutex
	kinds []Kind
	wake  chan struct{}
	alive map[string]string // jobs under way here, and their pool
	works sync.WaitGroup
}

// ErrTooMany: this person or extension already has many jobs waiting.
var ErrTooMany = errors.New("too many operations are waiting")

func (r *Runner) Register(k Kind) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.kinds = append(r.kinds, k)
}

func (r *Runner) Kind(name string) (Kind, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, k := range r.kinds {
		if k.Name == name {
			return k, true
		}
	}
	return Kind{}, false
}

func (r *Runner) signal() chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.wake == nil {
		r.wake = make(chan struct{}, 1)
	}
	return r.wake
}

// Wake looks at the queue without waiting for the next turn.
func (r *Runner) Wake() {
	select {
	case r.signal() <- struct{}{}:
	default:
	}
}

// Add puts a job in the queue. When one of the same kind already waits or
// runs, it returns that one instead.
func (r *Runner) Add(ctx context.Context, kind, by string) (j store.Job, added bool, err error) {
	return r.AddFor(ctx, kind, "", by)
}

// Room is ErrTooMany when by already has many jobs waiting. Look at it before
// writing what the job will work on: AddFor does not refuse, since a way
// back must always be possible.
func (r *Runner) Room(ctx context.Context, by string) error {
	open, err := r.Store.OpenJobs(ctx)
	if err != nil {
		return err
	}
	n := 0
	for _, j := range open {
		if j.By == by {
			n++
		}
	}
	if n >= maxOpen {
		return ErrTooMany
	}
	return nil
}

// AddFor is Add for one subject: two different ones both wait their turn.
func (r *Runner) AddFor(ctx context.Context, kind, subject, by string) (j store.Job, added bool, err error) {
	return r.Put(ctx, store.Job{Kind: kind, Subject: subject, By: by})
}

// Put is AddFor for a job that says more about itself.
func (r *Runner) Put(ctx context.Context, j store.Job) (_ store.Job, added bool, err error) {
	if _, ok := r.Kind(j.Kind); !ok {
		return j, false, fmt.Errorf("unknown kind of job %q", j.Kind)
	}
	open, err := r.Store.OpenJobs(ctx)
	if err != nil {
		return j, false, err
	}
	for _, o := range open {
		if o.Kind == j.Kind && o.Subject == j.Subject {
			return o, false, nil
		}
	}
	now := r.Now().UTC()
	j.ID, j.State, j.CreatedAt, j.QueuedAt = rand.Text()[:20], store.JobQueued, now, now
	if err := r.Store.AddJob(ctx, j); err != nil {
		return j, false, err
	}
	r.Wake()
	return j, true, nil
}

// Loop does the jobs until ctx ends. Only one Cairn per database may run it.
func (r *Runner) Loop(ctx context.Context) {
	defer r.works.Wait()
	recovered := false
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	for ctx.Err() == nil {
		if !recovered {
			recovered = r.recover(ctx)
		}
		if recovered {
			r.dispatch(ctx)
		}
		select {
		case <-ctx.Done():
		case <-t.C:
		case <-r.signal():
		}
	}
}

// recover settles the jobs that ran when Cairn was cut.
func (r *Runner) recover(ctx context.Context) bool {
	open, err := r.Store.OpenJobs(ctx)
	if err != nil {
		r.log(ctx, "jobs: %v", err)
		return false
	}
	for _, j := range open {
		if j.State == store.JobRunning {
			j.Cuts++
			if err := r.cut(ctx, j); err != nil {
				r.log(ctx, "jobs: %s: %v", j.Kind, err)
				return false
			}
		}
	}
	return true
}

// cut puts a job that was stopped halfway back in the queue, or closes it.
func (r *Runner) cut(ctx context.Context, j store.Job) error {
	for i := range j.Steps {
		if j.Steps[i].State == store.JobRunning {
			j.Steps[i].State = store.JobInterrupted
		}
	}
	k, known := r.Kind(j.Kind)
	switch {
	case j.CancelBy != "":
		j.State = store.JobCanceled
	case known && k.AutoResume && j.Cuts < maxCuts:
		j.State = store.JobQueued // keeps its place
	default:
		j.State = store.JobInterrupted
	}
	if j.State != store.JobQueued {
		at := r.Now().UTC()
		j.EndedAt = &at
	}
	_, err := r.Store.SaveJob(ctx, j)
	return err
}

// dispatch starts the jobs that can run now.
func (r *Runner) dispatch(ctx context.Context) {
	open, err := r.Store.OpenJobs(ctx)
	if err != nil {
		r.log(ctx, "jobs: %v", err)
		return
	}
	limits := map[string]int{}
	if r.Limits != nil {
		limits = r.Limits()
	}
	now := r.Now()
	queue := slices.DeleteFunc(open, func(j store.Job) bool {
		return j.State != store.JobQueued || j.NotBefore != nil && now.Before(*j.NotBefore)
	})
	rank := func(j store.Job) int {
		k, _ := r.Kind(j.Kind)
		since := j.QueuedAt
		if j.NotBefore != nil && j.NotBefore.After(since) {
			since = *j.NotBefore
		}
		return k.Priority + int(now.Sub(since)/ageStep)
	}
	slices.SortStableFunc(queue, func(a, b store.Job) int { return cmp.Compare(rank(b), rank(a)) })
	for _, j := range queue {
		k, _ := r.Kind(j.Kind) // unknown: its run says so
		if total, same := r.running(k.Pool); total >= maxRunning {
			return
		} else if same >= max(limits[k.Pool], 1) {
			continue
		}
		release, err := r.reserve(ctx, k, j)
		if err != nil {
			if !errors.Is(err, turn.ErrHeld) {
				r.log(ctx, "jobs: %s: %v", j.Kind, err)
			}
			continue // looked at again at the next turn
		}
		j, err := r.Store.StartJob(ctx, j.ID, r.Now().UTC())
		if err != nil {
			release()
			if !errors.Is(err, store.ErrConflict) { // else canceled meanwhile
				r.log(ctx, "jobs: %v", err)
			}
			continue
		}
		r.setAlive(j.ID, k.Pool, true)
		r.works.Go(func() {
			defer r.Wake() // last: there is room for another
			defer r.setAlive(j.ID, k.Pool, false)
			defer release()
			r.run(ctx, j)
		})
	}
}

// reserve takes what a job uses. A job whose use cannot be told runs: its
// plan reads the same things and explains what is wrong.
func (r *Runner) reserve(ctx context.Context, k Kind, j store.Job) (release func(), err error) {
	if k.Uses == nil || r.Keys == nil {
		return func() {}, nil
	}
	var names []string
	if err := r.safely(func() (err error) { names, err = k.Uses(ctx, j); return err }); err != nil {
		names = nil
	}
	return r.Keys.Take(ctx, names...)
}

func (r *Runner) running(pool string) (total, same int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range r.alive {
		if p == pool {
			same++
		}
	}
	return len(r.alive), same
}

func (r *Runner) setAlive(id, pool string, on bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !on {
		delete(r.alive, id)
		return
	}
	if r.alive == nil {
		r.alive = map[string]string{}
	}
	r.alive[id] = pool
}

func (r *Runner) log(ctx context.Context, format string, args ...any) {
	if r.Logf != nil && ctx.Err() == nil {
		r.Logf(format, args...)
	}
}

// ErrCanceled is the cause of the end of a step that someone canceled.
var ErrCanceled = errors.New("canceled")

// work is a job under way. Its fields are read and written under mu.
type work struct {
	r     *Runner
	mu    sync.Mutex
	job   store.Job
	saved time.Time
	stop  context.CancelCauseFunc
}

func (r *Runner) run(ctx context.Context, j store.Job) {
	jctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	w := &work{r: r, job: j, stop: stop}
	watched := make(chan struct{})
	go func() { // a step that reports nothing can be canceled too
		defer close(watched)
		t := time.NewTicker(watchEvery)
		defer t.Stop()
		for {
			select {
			case <-jctx.Done():
				return
			case <-t.C:
				w.save(jctx, true)
			}
		}
	}()
	err := w.steps(jctx)
	stop(nil)
	<-watched

	end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	w.mu.Lock()
	defer w.mu.Unlock()
	failed := err != nil
	for _, st := range w.job.Steps {
		failed = failed || st.State == store.JobFailed
	}
	allDone := !failed
	for _, st := range w.job.Steps {
		allDone = allDone && st.State == store.JobDone
	}
	switch {
	case allDone: // even if a stop was asked at the last moment
		w.job.State = store.JobDone
	case w.job.CancelBy != "":
		w.job.State = store.JobCanceled
	case ctx.Err() != nil:
		if err := r.cut(end, w.job); err != nil && r.Logf != nil {
			r.Logf("jobs: %s: %v", j.Kind, err)
		}
		return
	default:
		w.job.State = store.JobFailed
		if err != nil {
			w.job.Error = short(err.Error())
		}
	}
	at := r.Now().UTC()
	w.job.EndedAt = &at
	r.saveEnd(ctx, w.job)
}

// saveEnd insists until the store answers: a job left running there could
// not be canceled and would keep another one from starting. When Cairn stops
// first, the job is found running, then settled, at the next start.
func (r *Runner) saveEnd(ctx context.Context, j store.Job) {
	for logged := false; ; logged = true {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		_, err := r.Store.SaveJob(c, j)
		cancel()
		if err == nil {
			return
		}
		if !logged && r.Logf != nil {
			r.Logf("jobs: %s: %v", j.Kind, err)
		}
		if errors.Is(err, store.ErrConflict) { // no longer running there
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(saveAgain):
		}
	}
}

// StopAll stops every open job, for a person to resume: what a restored
// database holds may be old, or already done since.
func StopAll(ctx context.Context, st store.JobStore, by string, at time.Time) (n int, err error) {
	open, err := st.OpenJobs(ctx)
	if err != nil {
		return 0, err
	}
	for _, j := range open {
		// One that was running is closed by recover, at the next start.
		if err := st.CancelJob(ctx, j.ID, by, at); err != nil && !errors.Is(err, store.ErrConflict) {
			return n, err
		}
		n++
	}
	return n, nil
}

// steps runs what is not done yet. The error is one of the plan: those of
// the steps are written with them.
func (w *work) steps(ctx context.Context) error {
	k, ok := w.r.Kind(w.job.Kind)
	if !ok {
		return errors.New("this Cairn does not know this kind of job")
	}
	var plan []Step
	err := w.r.safely(func() (err error) { plan, err = k.Plan(ctx, w.job); return err })
	if err != nil {
		return err
	}
	w.mu.Lock()
	before := map[string]store.JobStep{}
	for _, st := range w.job.Steps {
		before[st.Key] = st
	}
	w.job.Steps = make([]store.JobStep, len(plan))
	for i, p := range plan {
		w.job.Steps[i] = store.JobStep{Key: p.Key, Label: p.Label, About: p.About}
		if b := before[p.Key]; b.State == store.JobDone {
			w.job.Steps[i] = b
		}
	}
	w.mu.Unlock()
	for i, p := range plan {
		if w.job.Steps[i].State == store.JobDone {
			continue
		}
		if ctx.Err() != nil {
			return nil
		}
		if err := w.step(ctx, i, p); err != nil && p.Required {
			return nil
		}
	}
	return nil
}

func (w *work) step(ctx context.Context, i int, p Step) error {
	w.save(ctx, true) // shows the steps while it waits
	if !p.Alone {
		if !w.r.lock(ctx) {
			return ctx.Err()
		}
		if w.r.Lock != nil {
			defer w.r.Lock.Unlock()
		}
	}
	w.set(i, func(st *store.JobStep) { st.State = store.JobRunning })
	w.save(ctx, true)
	sctx, cancel := context.WithTimeout(ctx, cmp.Or(p.Timeout, StepTimeout))
	defer cancel()
	err := w.r.safely(func() error { return p.Run(sctx, &Progress{w, i, ctx}) })
	w.set(i, func(st *store.JobStep) {
		switch {
		case err == nil:
			st.State = store.JobDone
		case ctx.Err() != nil: // stopped, not failed
			st.State = store.JobInterrupted
			if errors.Is(context.Cause(ctx), ErrCanceled) {
				st.State = store.JobCanceled
			}
		default:
			st.State, st.Note = store.JobFailed, short(err.Error())
		}
	})
	w.save(ctx, true)
	return err
}

// lock waits for its turn on the systems.
func (r *Runner) lock(ctx context.Context) bool {
	if r.Lock == nil {
		return ctx.Err() == nil
	}
	return turn.Wait(ctx, r.Lock)
}

func (w *work) set(i int, change func(*store.JobStep)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	change(&w.job.Steps[i])
}

// save writes the job, at most once per saveEvery unless now is set, and
// stops it when someone canceled it.
func (w *work) save(ctx context.Context, now bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !now && time.Since(w.saved) < saveEvery {
		return
	}
	w.saved = time.Now()
	by, err := w.r.Store.SaveJob(ctx, w.job)
	if err != nil {
		w.r.log(ctx, "jobs: %s: %v", w.job.Kind, err)
		return
	}
	if by != "" {
		w.job.CancelBy = by
		w.stop(ErrCanceled)
	}
}

// Progress is how a step tells where it stands.
type Progress struct {
	w   *work
	i   int
	ctx context.Context
}

// Set tells how much is done; total 0 when unknown.
func (p *Progress) Set(done, total int) {
	p.w.set(p.i, func(st *store.JobStep) {
		if st.Since == nil || done < st.Done {
			at := p.w.r.Now().UTC()
			st.Since, st.First = &at, done
		}
		st.Done, st.Total = done, total
	})
	p.w.save(p.ctx, false)
}

// Note is the result shown next to the step. An error replaces it.
func (p *Progress) Note(text string) {
	p.w.set(p.i, func(st *store.JobStep) { st.Note = short(text) })
}

func short(s string) string {
	if r := []rune(s); len(r) > maxNote {
		return string(r[:maxNote]) + "…"
	}
	return s
}

func (r *Runner) safely(fn func() error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("panic: %v", v)
			if r.Logf != nil {
				r.Logf("jobs: %v\n%s", err, debug.Stack())
			}
		}
	}()
	return fn()
}
