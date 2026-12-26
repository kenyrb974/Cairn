package tasks

import (
	"context"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

func at(t *testing.T, spec string) Schedule {
	t.Helper()
	s, err := ParseSchedule(spec, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// After a stop, a missed report is made once; a missed suspension waits.
func TestCatchUpAfterRestart(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	st := memory.New()
	ctx := context.Background()
	for _, n := range []string{"report", "suspend", "fresh"} {
		start := now.Add(-50 * time.Hour)
		if n == "fresh" {
			start = now.Add(-time.Hour)
		}
		if err := st.SaveTaskRun(ctx, store.TaskRun{Task: n, Start: start, End: start, OK: true}); err != nil {
			t.Fatal(err)
		}
	}
	run := func(context.Context) (string, error) { return "", nil }
	nine, eleven := at(t, "daily 09:00"), at(t, "daily 11:00")
	s := &Scheduler{Store: st, Runs: st, Now: func() time.Time { return now }, Tasks: []Task{
		{Name: "report", Schedule: nine, Run: run}, {Name: "suspend", Schedule: nine, Run: run, NoCatchUp: true},
		{Name: "fresh", Schedule: eleven, Run: run}, {Name: "new", Schedule: nine, Run: run}, {Name: "read", Schedule: nine, Run: run, AtOnce: true},
	}}
	s.defaults()
	s.start(ctx)
	tomorrow := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	for name, want := range map[string]time.Time{"report": now, "suspend": tomorrow, "fresh": tomorrow.Add(2 * time.Hour), "new": tomorrow, "read": now} {
		if got := s.next[name]; !got.Equal(want) {
			t.Errorf("%s: next %s, want %s", name, got, want)
		}
	}
}

// A task turned off while it waited for its turn does not run.
func TestSetStopsAWaitingTask(t *testing.T) {
	ran := false
	task := Task{Name: "suspend", Schedule: at(t, "daily 09:00"), Run: func(context.Context) (string, error) { ran = true; return "", nil }}
	s := &Scheduler{Store: memory.New(), Tasks: []Task{task}}
	s.defaults()
	s.Lock.TryLock()
	done := make(chan error)
	go func() { _, err := s.RunNow(context.Background(), "suspend"); done <- err }()
	time.Sleep(20 * time.Millisecond)
	s.Set(nil)
	s.Lock.Unlock()
	if err := <-done; err == nil || ran {
		t.Fatalf("err %v, ran %v", err, ran)
	}
}
