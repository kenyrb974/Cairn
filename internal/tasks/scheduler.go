// Package tasks runs Cairn's internal scheduled jobs: inventory refresh,
// payment import, daily drift report, weekly report and the suspension of
// overdue services. Each run is written to the audit log; reports go to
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
)

// Task is one scheduled job.
type Task struct {
	Name     string
	Schedule Schedule
	// Run does the work and returns a one-line summary for the audit log.
	Run func(ctx context.Context) (string, error)
}

// Scheduler runs tasks one at a time. Run it in a single process: two
// processes with the same tasks would run them twice.
type Scheduler struct {
	Tasks []Task
	Store store.Store // audit log
	// Lock is held while a task runs. Share it with the web console so a
	// task and a console action never touch the sources at the same time.
	Lock    *sync.Mutex
	Timeout time.Duration // per run; default 10m
	Now     func() time.Time
	Logf    func(format string, args ...any)
	Alerts  *alert.Monitor // told about each failed run (nil: none)
	// After is time.After; tests replace it.
	After func(time.Duration) <-chan time.Time
}

// Actor is the audit log author of scheduled runs.
const Actor = "cairn:tasks"

func (s *Scheduler) defaults() {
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
}

// Plan lists the tasks with their next run after now, soonest first.
func (s *Scheduler) Plan() []Planned {
	s.defaults()
	now := s.Now()
	out := make([]Planned, 0, len(s.Tasks))
	for _, t := range s.Tasks {
		out = append(out, Planned{Name: t.Name, Schedule: t.Schedule.String(), Next: t.Schedule.Next(now)})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Next.Before(out[j].Next) })
	return out
}

var ErrUnknownTask = errors.New("unknown task")

// RunNow runs one task by name, under the lock, and audits it.
func (s *Scheduler) RunNow(ctx context.Context, name string) (string, error) {
	s.defaults()
	for _, t := range s.Tasks {
		if t.Name == name {
			return s.run(ctx, t)
		}
	}
	return "", fmt.Errorf("%w %q", ErrUnknownTask, name)
}

// Loop runs every task at its schedule until ctx ends. A run that is
// missed (the machine slept, a long task) is done once, not caught up.
func (s *Scheduler) Loop(ctx context.Context) {
	s.defaults()
	if len(s.Tasks) == 0 {
		return
	}
	next := make([]time.Time, len(s.Tasks))
	now := s.Now()
	for i, t := range s.Tasks {
		next[i] = t.Schedule.Next(now)
		s.Logf("tâche %s : prochain passage %s", t.Name, next[i].Format("2006-01-02 15:04"))
	}
	for {
		soonest := 0
		for i := range next {
			if next[i].Before(next[soonest]) {
				soonest = i
			}
		}
		if wait := next[soonest].Sub(s.Now()); wait > 0 {
			select {
			case <-ctx.Done():
				return
			case <-s.After(wait):
			}
			// Re-check: the clock may have jumped, or After fired early.
			if s.Now().Before(next[soonest]) {
				continue
			}
		}
		if ctx.Err() != nil {
			return
		}
		t := s.Tasks[soonest]
		s.run(ctx, t)
		next[soonest] = t.Schedule.Next(s.Now())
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
	s.Lock.Lock()
	defer s.Lock.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err // stopped while waiting for its turn
	}
	start := s.Now()
	rctx, cancel := context.WithTimeout(ctx, s.Timeout)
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
