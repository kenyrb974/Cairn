package jobs

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/internal/turn"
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

// away is a store that does not answer for a while.
type away struct {
	*memory.Store
	down atomic.Bool
}

func (a *away) SaveJob(ctx context.Context, j store.Job) (string, error) {
	if a.down.Load() {
		return "", errors.New("no answer")
	}
	return a.Store.SaveJob(ctx, j)
}

// The store is away when the job ends: its end is written later, unless
// Cairn stops before.
func TestEndIsNotLost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := &away{Store: memory.New()}
		runs := 0
		r := newRunner(st.Store, Kind{Name: "a", AutoResume: true, Plan: plan(step("1", func(context.Context, *Progress) error {
			runs++
			st.down.Store(true)
			return nil
		}))})
		r.Store = st
		id := add(t, r, "a")
		stop := start(t, r)
		time.Sleep(time.Minute)
		if j := get(t, st.Store, id); j.State != store.JobRunning {
			t.Fatalf("written without a store: %s", states(j))
		}
		st.down.Store(false)
		time.Sleep(2 * saveAgain)
		if j := get(t, st.Store, id); states(j) != "done done" || j.EndedAt == nil || runs != 1 {
			t.Errorf("%s after %d runs", states(j), runs)
		}

		id = add(t, r, "a")
		time.Sleep(time.Minute)
		stop() // does not wait for the store
		st.down.Store(false)
		if !r.recover(t.Context()) || get(t, st.Store, id).State != store.JobQueued {
			t.Error("not back in the queue")
		}
	})
}

func TestStopAll(t *testing.T) {
	st := memory.New()
	r := newRunner(st, Kind{Name: "a", AutoResume: true, Plan: plan(step("1", ok))}, Kind{Name: "b", Plan: plan(step("1", ok))})
	waiting, running := add(t, r, "a"), add(t, r, "b")
	if _, err := st.StartJob(t.Context(), running, time.Now()); err != nil {
		t.Fatal(err)
	}
	for range 2 { // a restore cut halfway starts over
		if _, err := StopAll(t.Context(), st, "keny", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if !r.recover(t.Context()) {
		t.Fatal("not recovered")
	}
	for _, id := range []string{waiting, running} {
		if j := get(t, st, id); j.State != store.JobCanceled || j.CancelBy != "keny" {
			t.Errorf("%+v", j)
		}
		if err := st.ResumeJob(t.Context(), id, "bob", time.Now()); err != nil {
			t.Errorf("a person cannot resume it: %v", err)
		}
	}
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

// TestSeveralAtOnce: limits by pool, one job at a time on a thing, and the
// order of the queue.
func TestSeveralAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := memory.New()
		r := newRunner(st)
		r.Keys = &turn.Keys{}
		var limit atomic.Int64
		limit.Store(2)
		r.Limits = func() map[string]int { return map[string]int{"copy": int(limit.Load())} }
		var mu sync.Mutex
		var began []string
		busy, most := 0, 0
		work := func(_ context.Context, j store.Job) ([]Step, error) {
			return []Step{{Key: "1", Alone: true, Run: func(ctx context.Context, _ *Progress) error {
				mu.Lock()
				began = append(began, j.Subject)
				busy++
				most = max(most, busy)
				mu.Unlock()
				select {
				case <-time.After(time.Minute):
				case <-ctx.Done():
				}
				mu.Lock()
				busy--
				mu.Unlock()
				return ctx.Err()
			}}}, nil
		}
		// The server is the first letter of the subject.
		uses := func(_ context.Context, j store.Job) ([]string, error) { return []string{j.Subject[:1]}, nil }
		r.Register(Kind{Name: "copy", Pool: "copy", Uses: uses, Plan: work})
		r.Register(Kind{Name: "return", Pool: "copy", Priority: 10, Uses: uses, Plan: work})
		r.Register(Kind{Name: "other", Pool: "other", Uses: func(context.Context, store.Job) ([]string, error) { return nil, errors.New("gone") }, Plan: work})
		for _, j := range [][2]string{{"copy", "a1"}, {"copy", "a2"}, {"copy", "b1"}, {"copy", "c1"}, {"return", "d1"}, {"other", "x"}} {
			if _, _, err := r.AddFor(t.Context(), j[0], j[1], "keny"); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Second)
		}
		held, err := r.Keys.Take(t.Context(), "b") // an action
		if err != nil {
			t.Fatal(err)
		}
		stop := start(t, r)
		look := func(want ...string) {
			t.Helper()
			time.Sleep(30 * time.Second)
			mu.Lock()
			defer mu.Unlock()
			got := slices.Clone(began)
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("began %v, want %v", got, want)
			}
		}
		look("d1", "a1", "x")
		if _, err := r.Keys.Take(t.Context(), "a"); !errors.Is(err, turn.ErrHeld) {
			t.Errorf("an action may touch a server being copied: %v", err)
		}
		time.Sleep(time.Minute)
		look("d1", "a1", "x", "a2", "c1") // b is not free
		held()
		time.Sleep(2 * time.Minute)
		look("d1", "a1", "x", "a2", "c1", "b1")
		if most != 3 {
			t.Errorf("%d at once", most)
		}
		// Stopping waits for all of them.
		limit.Store(5)
		for _, x := range []string{"e", "f", "g"} {
			_, _, _ = r.AddFor(t.Context(), "copy", x, "keny")
		}
		time.Sleep(10 * time.Second)
		stop()
		mu.Lock()
		defer mu.Unlock()
		if busy != 0 || most != 3 {
			t.Errorf("%d still busy", busy)
		}
	})
}

func TestNothingWaitsForever(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := memory.New()
		var order []string
		run := func(_ context.Context, j store.Job) ([]Step, error) {
			return []Step{{Key: "1", Alone: true, Run: func(context.Context, *Progress) error {
				order = append(order, j.Subject)
				return nil
			}}}, nil
		}
		r := newRunner(st, Kind{Name: "low", Plan: run}, Kind{Name: "high", Priority: 3, Plan: run})
		_, _, _ = r.AddFor(t.Context(), "low", "old", "keny")
		time.Sleep(4 * ageStep)
		_, _, _ = r.AddFor(t.Context(), "low", "new", "keny")
		_, _, _ = r.AddFor(t.Context(), "high", "urgent", "keny")
		stop := start(t, r)
		time.Sleep(time.Second)
		stop()
		if !slices.Equal(order, []string{"old", "urgent", "new"}) {
			t.Errorf("%v", order)
		}
	})
}

func TestRoom(t *testing.T) {
	r := newRunner(memory.New(), Kind{Name: "a", Plan: plan(step("1", ok))})
	for i := range maxOpen {
		if err := r.Room(t.Context(), "keny"); err != nil {
			t.Fatalf("%d: %v", i, err)
		}
		if _, _, err := r.AddFor(t.Context(), "a", string(rune('A'+i)), "keny"); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Room(t.Context(), "keny"); !errors.Is(err, ErrTooMany) {
		t.Errorf("no limit: %v", err)
	}
	if err := r.Room(t.Context(), "bob"); err != nil {
		t.Errorf("another person: %v", err)
	}
}
