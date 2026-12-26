package jobs

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

func newRunner(st *memory.Store, kinds ...Kind) *Runner {
	r := &Runner{Store: st, Lock: &sync.Mutex{}, Now: time.Now}
	for _, k := range kinds {
		r.Register(k)
	}
	return r
}

func plan(steps ...Step) func(context.Context, store.Job) ([]Step, error) {
	return func(context.Context, store.Job) ([]Step, error) { return steps, nil }
}

func step(key string, run func(ctx context.Context, p *Progress) error) Step {
	return Step{Key: key, Label: key, Run: run}
}

func ok(context.Context, *Progress) error { return nil }

func add(t *testing.T, r *Runner, kind string) string {
	t.Helper()
	j, added, err := r.Add(t.Context(), kind, "keny")
	if err != nil || !added {
		t.Fatalf("add %s: %v %v", kind, added, err)
	}
	return j.ID
}

func get(t *testing.T, st *memory.Store, id string) store.Job {
	t.Helper()
	j, err := st.JobByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func states(j store.Job) string {
	out := []string{j.State}
	for _, s := range j.Steps {
		out = append(out, s.State)
	}
	return strings.Join(out, " ")
}

// start runs the loop until stop.
func start(t *testing.T, r *Runner) (stop func()) {
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	wg.Go(func() { r.Loop(ctx) })
	return func() { cancel(); wg.Wait() }
}

func TestQueueAndFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := memory.New()
		var order []string
		mark := func(s string, err error) func(context.Context, *Progress) error {
			return func(_ context.Context, p *Progress) error {
				order = append(order, s)
				p.Set(1, 2)
				p.Note("noted")
				return err
			}
		}
		broken := errors.New("source down")
		r := newRunner(st,
			Kind{Name: "a", Plan: plan(step("1", mark("a1", nil)), step("2", mark("a2", broken)), step("3", mark("a3", nil)))},
			Kind{Name: "b", Plan: plan(Step{Key: "1", Required: true, Run: mark("b1", broken)}, step("2", mark("b2", nil)))},
			Kind{Name: "c", Plan: plan(step("1", func(context.Context, *Progress) error { panic("boom") }))},
			Kind{Name: "d", Plan: func(context.Context, store.Job) ([]Step, error) { return nil, broken }},
		)
		a, b, c, d := add(t, r, "a"), add(t, r, "b"), add(t, r, "c"), add(t, r, "d")
		if j, added, err := r.Add(t.Context(), "a", "bob"); added || err != nil || j.ID != a {
			t.Error("the same job is in the queue twice")
		}
		if _, _, err := r.Add(t.Context(), "nope", "bob"); err == nil {
			t.Error("unknown kind accepted")
		}
		stop := start(t, r)
		synctest.Wait()
		if want := []string{"a1", "a2", "a3", "b1"}; !slices.Equal(order, want) {
			t.Errorf("order %v, want %v", order, want)
		}
		for id, want := range map[string]string{a: "failed done failed done", b: "failed failed ", c: "failed failed", d: "failed"} {
			if got := states(get(t, st, id)); got != want {
				t.Errorf("%q, want %q", got, want)
			}
		}
		j := get(t, st, a)
		if s := j.Steps[0]; s.Note != "noted" || s.Done != 1 || s.Total != 2 || j.EndedAt == nil {
			t.Errorf("%+v", j)
		}
		if j.Steps[1].Note != "source down" || get(t, st, d).Error != "source down" {
			t.Error("the error is lost")
		}

		// Resumed: what ended well is not done again.
		order, broken = nil, nil
		if err := st.ResumeJob(t.Context(), a, "bob", time.Now()); err != nil {
			t.Fatal(err)
		}
		r.Wake()
		synctest.Wait()
		if len(order) != 1 || order[0] != "a2" {
			t.Errorf("done again: %v", order)
		}
		stop()
	})
}

func TestCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := memory.New()
		waits := func(ctx context.Context, _ *Progress) error { <-ctx.Done(); return ctx.Err() }
		r := newRunner(st, Kind{Name: "a", Plan: plan(step("1", ok), step("2", waits), step("3", ok))}, Kind{Name: "b", Plan: plan(step("1", ok))})
		a, b := add(t, r, "a"), add(t, r, "b")
		stop := start(t, r)
		synctest.Wait()
		if err := st.CancelJob(t.Context(), b, "bob", time.Now()); err != nil { // still waiting
			t.Fatal(err)
		}
		if got := states(get(t, st, b)); got != "canceled" {
			t.Errorf("waiting job: %q", got)
		}
		if err := st.CancelJob(t.Context(), a, "bob", time.Now()); err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Second) // no step reports anything: it is seen all the same
		synctest.Wait()
		if got := states(get(t, st, a)); got != "canceled done canceled " {
			t.Errorf("running job: %q", got)
		}
		if err := st.CancelJob(t.Context(), a, "bob", time.Now()); !errors.Is(err, store.ErrConflict) {
			t.Errorf("canceled twice: %v", err)
		}
		stop()
	})
}

// A stop of Cairn: the job goes on at the next start if its kind allows it.
func TestStopAndStartAgain(t *testing.T) {
	for _, auto := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			st := memory.New()
			first := 0
			slow := func(ctx context.Context, _ *Progress) error { <-ctx.Done(); return ctx.Err() }
			kind := func(run func(context.Context, *Progress) error) Kind {
				return Kind{Name: "a", AutoResume: auto, Plan: plan(step("1", func(context.Context, *Progress) error { first++; return nil }), step("2", run))}
			}
			r := newRunner(st, kind(slow))
			id := add(t, r, "a")
			stop := start(t, r)
			synctest.Wait()
			stop()
			want := "interrupted done interrupted"
			if auto {
				want = "queued done interrupted"
			}
			if got := states(get(t, st, id)); got != want {
				t.Fatalf("after the stop: %q, want %q", got, want)
			}
			stop = start(t, newRunner(st, kind(ok)))
			synctest.Wait()
			if auto {
				want = "done done done"
			}
			if got := states(get(t, st, id)); got != want || first != 1 {
				t.Errorf("after the start: %q, want %q; first step run %d times", got, want, first)
			}
			stop()
		})
	}
}

// A crash leaves the job running. One that crashes Cairn each time stops.
func TestAfterACrash(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := memory.New()
		r := newRunner(st, Kind{Name: "a", AutoResume: true, Plan: plan(step("1", ok))})
		id := add(t, r, "a")
		for i := range maxCuts {
			if _, err := st.StartJob(t.Context(), id, time.Now()); err != nil {
				t.Fatalf("crash %d: %v", i, err)
			}
			if !r.recover(t.Context()) {
				t.Fatal("not recovered")
			}
		}
		if j := get(t, st, id); j.State != store.JobInterrupted || j.EndedAt == nil {
			t.Errorf("%+v", j)
		}
		if err := st.ResumeJob(t.Context(), id, "bob", time.Now()); err != nil || get(t, st, id).Cuts != 0 {
			t.Error("a person cannot resume it")
		}
	})
}

// The systems are free between two steps, and an action under way is waited for.
func TestLockIsHeldForOneStep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := memory.New()
		r := newRunner(st)
		held := func(context.Context, *Progress) error {
			if r.Lock.(*sync.Mutex).TryLock() {
				t.Error("a step runs without the lock")
			}
			return nil
		}
		r.Register(Kind{Name: "a", Plan: plan(step("1", held), step("2", held))})
		r.Lock.TryLock()
		id := add(t, r, "a")
		stop := start(t, r)
		time.Sleep(time.Second)
		if got := states(get(t, st, id)); got != "running  " {
			t.Errorf("while an action runs: %q", got)
		}
		r.Lock.Unlock()
		time.Sleep(time.Second)
		if got := states(get(t, st, id)); got != "done done done" {
			t.Errorf("after it: %q", got)
		}
		if !r.Lock.(*sync.Mutex).TryLock() {
			t.Error("the lock is kept")
		}
		stop()
	})
}
