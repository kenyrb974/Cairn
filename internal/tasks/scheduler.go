// Package tasks runs Cairn's internal scheduled jobs: inventory refresh,
// payment import, daily drift report, weekly report, expiry dates and the
// suspension of overdue services. Each run is written to the audit log; reports go to
// a Publisher (files by default).
package tasks

import (
	"context"
	"errors"
	"fmt"
	"log"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/turn"
)

// Task is one scheduled job.
type Task struct {
	Name     string
	Schedule Schedule
	// Run does the work and returns a one-line summary for the audit log.
	Run func(ctx context.Context) (string, error)
	// AtOnce: when it never ran, the first run does not wait.
	AtOnce bool
	// NoCatchUp: a run missed while Cairn was stopped is skipped.
	NoCatchUp bool
	// Quiet: a success is not written to the audit log (frequent reads).
	Quiet bool
	// Apart: it does not touch the sources, so it does not hold Lock and
	// nobody waits for it to act on a customer.
	Apart bool
	// Long: Apart, and for hours. It does not hold up the others Apart.
	Long bool
	// Limit replaces the time a run may take (0: that of the scheduler).
	Limit time.Duration
}

// longest a Long task may last.
const longest = 4 * time.Hour

// Scheduler runs tasks one at a time, those Apart excepted: they go on while
// the others keep their schedule. Only one process
// may Loop on a database: see duty in internal/cli.
type Scheduler struct {
	Tasks []Task
	Store store.Store // audit log
	// Lock is held while a task runs. Share it with the web console so a
	// task and a console action never touch the sources at the same time.
	Lock    turn.Lock
	Timeout time.Duration // per run; default 10m
	Now     func() time.Time
	Logf    func(format string, args ...any)
	Alerts  *alert.Monitor // told about each failed run (nil: none)
	// After is time.After; tests replace it.
	After func(time.Duration) <-chan time.Time
	// Runs remembers the last run of each task across restarts (nil: no).
	Runs store.TaskRunStore

	once    sync.Once
	mu      sync.Mutex // Tasks once the loop runs, and what follows
	next    map[string]time.Time
	running map[string]bool
	begun   map[string]bool // Apart or Long, begun by the loop
	apart   sync.Mutex      // held by the tasks that run Apart
	long    sync.Mutex      // by those that are Long
	wake    chan struct{}
}

// Actor is the audit log author of scheduled runs.
const Actor = "cairn:tasks"

func (s *Scheduler) defaults() { s.once.Do(s.setDefaults) }

func (s *Scheduler) setDefaults() {
	s.wake = make(chan struct{}, 1)
	if s.Now == nil {
		s.Now = time.Now
	}
	if s.Logf == nil {
		s.Logf = func(string, ...any) {}
	}
	if s.After == nil {
		s.After = time.After
	}
	if s.Timeout == 0 {
		s.Timeout = 10 * time.Minute
	}
	if s.Lock == nil {
		s.Lock = &sync.Mutex{}
	}
}

// Planned is a task and its next run.
type Planned struct {
	Name     string
	Schedule string
	Next     time.Time
	Running  bool
}

// Plan lists the tasks with their next run after now, soonest first.
func (s *Scheduler) Plan() []Planned {
	s.defaults()
	now := s.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Planned, 0, len(s.Tasks))
	for _, t := range s.Tasks {
		at, ok := s.next[t.Name]
		if !ok {
			at = t.Schedule.Next(now)
		}
		out = append(out, Planned{Name: t.Name, Schedule: t.Schedule.String(), Next: at, Running: s.running[t.Name]})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Next.Before(out[j].Next) })
	return out
}

var ErrUnknownTask = errors.New("unknown task, or not turned on in the console or in tasks.json:")

// RunNow runs one task by name, under the lock, and audits it.
func (s *Scheduler) RunNow(ctx context.Context, name string) (string, error) {
	s.defaults()
	if t, ok := s.task(name); ok {
		return s.run(ctx, t)
	}
	return "", fmt.Errorf("%w %q", ErrUnknownTask, name)
}

func (s *Scheduler) task(name string) (Task, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.Tasks {
		if t.Name == name {
			return t, true
		}
	}
	return Task{}, false
}

// Set replaces the tasks of a running scheduler. A task whose schedule did
// not change keeps its next run; one under way ends normally.
func (s *Scheduler) Set(list []Task) {
	s.defaults()
	s.mu.Lock()
	old := map[string]string{}
	for _, t := range s.Tasks {
		old[t.Name] = t.Schedule.String()
	}
	next := map[string]time.Time{}
	for _, t := range list {
		if at, ok := s.next[t.Name]; ok && old[t.Name] == t.Schedule.String() {
			next[t.Name] = at
			continue
		}
		next[t.Name] = t.Schedule.Next(s.Now())
		if _, known := old[t.Name]; !known && t.AtOnce {
			next[t.Name] = s.Now()
		}
	}
	s.Tasks = list
	if s.next != nil { // the loop runs
		s.next = next
	}
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default: // already told
	}
}

// start sets the first run of each task. A run missed while Cairn was
// stopped is done once, now, except for the tasks that act on customers:
// they wait for their usual time.
func (s *Scheduler) start(ctx context.Context) {
	last := map[string]time.Time{}
	if s.Runs != nil {
		runs, err := s.Runs.TaskRuns(ctx)
		if err != nil {
			s.Logf("tâches : derniers passages illisibles : %v", err)
		}
		for _, r := range runs {
			last[r.Task] = r.Start
		}
	}
	now := s.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next = map[string]time.Time{}
	for _, t := range s.Tasks {
		at := t.Schedule.Next(now)
		if ran, ok := last[t.Name]; ok && !t.NoCatchUp {
			if due := t.Schedule.Next(ran); due.Before(at) {
				at = due
			}
		} else if !ok && t.AtOnce {
			at = now
		}
		if at.Before(now) {
			at = now
		}
		s.next[t.Name] = at
		s.Logf("tâche %s : prochain passage %s", t.Name, at.Format("2006-01-02 15:04"))
	}
}

func (s *Scheduler) soonest() (Task, time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var first Task
	var at time.Time
	for _, t := range s.Tasks {
		if n := s.next[t.Name]; first.Run == nil || n.Before(at) {
			first, at = t, n
		}
	}
	return first, at, first.Run != nil
}

// Loop runs every task at its schedule until ctx ends. A run that is
// missed (the machine slept, a long task) is done once, not caught up.
func (s *Scheduler) Loop(ctx context.Context) {
	s.defaults()
	s.start(ctx)
	s.begun = map[string]bool{}
	var aside sync.WaitGroup
	defer aside.Wait()
	for ctx.Err() == nil {
		t, at, ok := s.soonest()
		var timer <-chan time.Time
		if ok {
			wait := at.Sub(s.Now())
			if wait <= 0 && (t.Apart || t.Long) {
				s.mu.Lock()
				if s.next[t.Name].Equal(at) {
					s.next[t.Name] = t.Schedule.Next(s.Now())
				}
				already := s.begun[t.Name] // still at it since the last time
				s.begun[t.Name] = true
				s.mu.Unlock()
				if !already {
					aside.Go(func() {
						s.run(ctx, t)
						s.mu.Lock()
						defer s.mu.Unlock()
						delete(s.begun, t.Name)
					})
				}
				continue
			}
			if wait <= 0 {
				s.run(ctx, t)
				s.mu.Lock()
				// Unless Set removed it, or changed its schedule, meanwhile.
				if s.next[t.Name].Equal(at) {
					s.next[t.Name] = t.Schedule.Next(s.Now())
				}
				s.mu.Unlock()
				continue
			}
			timer = s.After(wait)
		}
		// Then look again: the clock may have jumped, or the tasks changed.
		select {
		case <-ctx.Done():
		case <-timer:
		case <-s.wake:
		}
	}
}

// runSafely turns a panic in a task into a failed run.
func runSafely(ctx context.Context, t Task) (summary string, err error) {
	defer func() {
		if v := recover(); v != nil {
			log.Printf("task %s: panic: %v\n%s", t.Name, v, debug.Stack())
			summary, err = "", fmt.Errorf("internal error: %v", v)
		}
	}()
	return t.Run(ctx)
}

func (s *Scheduler) run(ctx context.Context, t Task) (string, error) {
	lock := s.Lock
	switch {
	case t.Long:
		lock = &s.long
	case t.Apart:
		lock = &s.apart
	}
	if !turn.Wait(ctx, lock) {
		return "", ctx.Err()
	}
	defer lock.Unlock()
	// The settings may have changed while it waited: a suspension that was
	// just turned off must not run.
	t, ok := s.task(t.Name)
	if !ok {
		return "", ErrUnknownTask
	}
	s.setRunning(t.Name, true)
	defer s.setRunning(t.Name, false)
	start := s.Now()
	limit := s.Timeout
	if t.Long {
		limit = longest
	}
	if t.Limit > 0 {
		limit = t.Limit
	}
	rctx, cancel := context.WithTimeout(ctx, limit)
	summary, err := runSafely(rctx, t)
	cancel()
	step, detail := store.StepDone, summary
	if err != nil {
		step = store.StepFailed
		detail = err.Error()
		if summary != "" {
			detail = summary + " ; " + detail
		}
		s.Logf("tâche %s : échec : %s", t.Name, detail)
		if ctx.Err() == nil { // not when Cairn is being stopped
			s.Alerts.ActionFailed(ctx, Actor, "task."+t.Name, "tasks", detail)
		}
	} else {
		s.Logf("tâche %s : %s (%s)", t.Name, summary, s.Now().Sub(start).Round(time.Second))
	}
	if len(detail) > 300 {
		detail = strings.ToValidUTF8(detail[:300], "")
	}
	actx, acancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer acancel()
	if s.Runs != nil {
		if rerr := s.Runs.SaveTaskRun(actx, store.TaskRun{Task: t.Name, Start: start.UTC(), End: s.Now().UTC(), OK: err == nil, Summary: detail}); rerr != nil {
			s.Logf("tâche %s : passage non enregistré : %v", t.Name, rerr)
		}
	}
	if t.Quiet && err == nil {
		return summary, nil
	}
	if aerr := s.Store.AppendAudit(actx, store.AuditEvent{
		Time: s.Now(), Actor: Actor, Action: "task." + t.Name, Target: "tasks", Step: step,
		OpID: t.Name + "-" + start.UTC().Format("20060102T150405"), Detail: detail,
	}); aerr != nil {
		s.Logf("tâche %s : journal d'audit indisponible : %v", t.Name, aerr)
		if err == nil {
			err = aerr
		}
	}
	return summary, err
}

func (s *Scheduler) setRunning(name string, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running == nil {
		s.running = map[string]bool{}
	}
	s.running[name] = on
}
