package tasks

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/overdue"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

func paris(t *testing.T) *time.Location {
	loc, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Skip("no tzdata:", err)
	}
	return loc
}

func TestParseSchedule(t *testing.T) {
	loc := paris(t)
	// Monday 14 December 2026, 10:00 in Paris.
	at := time.Date(2026, 12, 14, 10, 0, 0, 0, loc)
	for spec, want := range map[string]time.Time{
		"every 15m":        at.Add(15 * time.Minute),
		"daily 06:00":      time.Date(2026, 12, 15, 6, 0, 0, 0, loc),
		"daily 10:30":      time.Date(2026, 12, 14, 10, 30, 0, 0, loc),
		"Weekly MON 07:00": time.Date(2026, 12, 21, 7, 0, 0, 0, loc), // 14/12 is a Monday at 10:00: next week
		"monthly 2 07:00":  time.Date(2027, 1, 2, 7, 0, 0, 0, loc),
		"monthly 14 10:30": time.Date(2026, 12, 14, 10, 30, 0, 0, loc),
		"weekly fri 18:15": time.Date(2026, 12, 18, 18, 15, 0, 0, loc),
	} {
		s, err := ParseSchedule(spec, loc)
		if err != nil {
			t.Fatalf("%s: %v", spec, err)
		}
		if got := s.Next(at); !got.Equal(want) {
			t.Errorf("%s: next = %s, want %s", spec, got, want)
		}
	}
	for _, bad := range []string{"", "every 10s", "every", "daily 25:00", "weekly lundi 07:00", "hourly", "daily 6h", "monthly 31 07:00", "monthly 0 07:00", "monthly 07:00"} {
		if _, err := ParseSchedule(bad, loc); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestDailyAcrossDST(t *testing.T) {
	loc := paris(t)
	s, _ := ParseSchedule("daily 06:00", loc)
	// Night of 28 to 29 March 2026: clocks go forward.
	got := s.Next(time.Date(2026, 3, 28, 7, 0, 0, 0, loc))
	if want := time.Date(2026, 3, 29, 6, 0, 0, 0, loc); !got.Equal(want) || got.In(loc).Hour() != 6 {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestRunNowAudits(t *testing.T) {
	st := memory.New()
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	s := &Scheduler{Store: st, Now: func() time.Time { return now }, Tasks: []Task{
		{Name: "ok", Schedule: every{time.Hour}, Run: func(context.Context) (string, error) { return "3 trucs", nil }},
		{Name: "ko", Schedule: every{time.Hour}, Run: func(context.Context) (string, error) { return "", errors.New("boom") }},
	}}
	if sum, err := s.RunNow(context.Background(), "ok"); err != nil || sum != "3 trucs" {
		t.Fatal(sum, err)
	}
	if _, err := s.RunNow(context.Background(), "ko"); err == nil {
		t.Fatal("error lost")
	}
	if _, err := s.RunNow(context.Background(), "nope"); !errors.Is(err, ErrUnknownTask) {
		t.Fatal(err)
	}
	ev, _ := st.ListAudit(context.Background(), store.AuditFilter{})
	if len(ev) != 2 {
		t.Fatalf("audit: %+v", ev)
	}
	for _, e := range ev {
		if e.Actor != Actor || !strings.HasPrefix(e.Action, "task.") {
			t.Fatalf("bad event %+v", e)
		}
		if e.Action == "task.ko" && (e.Step != store.StepFailed || e.Detail != "boom") {
			t.Fatalf("bad failure event %+v", e)
		}
	}
}

// fakeClock moves time forward when the scheduler waits.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
	ch := make(chan time.Time, 1)
	ch <- c.now
	return ch
}

func TestLoopRunsInOrderAndHoldsTheLock(t *testing.T) {
	clk := &fakeClock{now: time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lock := &sync.Mutex{}
	var runs []string
	task := func(name string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) {
			if lock.TryLock() {
				t.Errorf("%s ran without the lock", name)
				lock.Unlock()
			}
			runs = append(runs, name+"@"+clk.Now().Format("15:04"))
			if len(runs) == 5 {
				cancel()
			}
			return "", nil
		}
	}
	s := &Scheduler{Store: memory.New(), Lock: lock, Now: clk.Now, After: clk.After, Tasks: []Task{
		{Name: "a", Schedule: every{40 * time.Minute}, Run: task("a")},
		{Name: "b", Schedule: every{time.Hour}, Run: task("b")},
	}}
	s.Loop(ctx)
	if got := strings.Join(runs, " "); got != "a@00:40 b@01:00 a@01:20 a@02:00 b@02:00" {
		t.Fatalf("runs: %s", got)
	}
}

func TestConfigAndBuild(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tasks.json")
	write := func(s string) {
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"reports_dir": "` + filepath.ToSlash(filepath.Join(dir, "r")) + `",
		"inventory": {"schedule": "every 15m"},
		"drift_report": {"schedule": "daily 06:00"},
		"weekly_report": {"schedule": "weekly mon 07:00", "disabled": true},
		"overdue": {"schedule": "daily 09:00", "grace_days": 10, "exclude_customers": ["vip@example.com"]}}`)
	c, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Overdue.Mode != ModeSimulation || c.Overdue.Policy.Apply || c.Overdue.MaxPerRun != 5 || c.Overdue.GraceDays != 10 {
		t.Fatalf("overdue defaults: %+v", c.Overdue)
	}

	st := memory.New()
	svc := core.SourceRef{System: "clientxcms", Instance: "main", ID: "1"}
	srv := core.SourceRef{System: "pterodactyl", Instance: "eu", ID: "9"}
	inv := &core.Inventory{
		Sources:  []core.SourceInfo{{Name: "main", Kind: core.KindBilling, OK: true}, {Name: "eu", Kind: core.KindPanel, OK: true}},
		Services: []core.Service{{Ref: svc, Status: core.StatusActive, DueDate: time.Now().AddDate(0, 0, -30)}},
		Servers:  []core.Server{{Ref: srv, Suspended: true}},
		Links:    []core.Link{{Service: svc, Server: srv, Method: core.LinkExternalID}},
	}
	tasks, err := Build(c, Deps{Store: st, Collect: func(context.Context) *core.Inventory { return inv },
		Resolve: func(string) (any, bool) { return nil, false }})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tk := range tasks {
		names = append(names, tk.Name)
	}
	if strings.Join(names, ",") != "drift_report,inventory,overdue" {
		t.Fatalf("tasks: %v", names)
	}
	s := &Scheduler{Store: st, Tasks: tasks}
	sum, err := s.RunNow(context.Background(), NameDriftReport)
	if err != nil || !strings.Contains(sum, "haute 1") { // D01: active service, suspended server
		t.Fatalf("drift: %q %v", sum, err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "r", "drift_report-*"))
	if len(files) != 2 {
		t.Fatalf("report files: %v", files)
	}
	if sum, err := s.RunNow(context.Background(), NameOverdue); err != nil || !strings.HasPrefix(sum, "simulation") {
		t.Fatalf("overdue: %q %v", sum, err)
	}
	if _, err := st.LatestInventory(context.Background()); err != nil {
		t.Fatal("drift report did not save the inventory")
	}

	write(`{"overdue": {"schedule": "daily 09:00", "mode": "yolo"}}`)
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("bad mode accepted")
	}
	write(`{"overdue": {"schedule": "daily 09:00", "apply": true}}`)
	if _, err := LoadConfig(path); err == nil {
		t.Fatal(`"apply" must not be a JSON field: only mode turns actions on`)
	}
}

func TestExampleFileLoads(t *testing.T) {
	c, err := LoadConfig("../../tasks.example.json")
	if err != nil {
		t.Fatal(err)
	}
	if c.Overdue == nil || c.Overdue.Policy.Apply || c.Overdue.Mode != ModeSimulation {
		t.Fatal("the example must stay in simulation")
	}
}

type sink struct{ titles, lines []string }

func (*sink) Name() string          { return "sink" }
func (*sink) Wants(alert.Kind) bool { return true }
func (s *sink) Send(_ context.Context, e alert.Event) error {
	s.titles = append(s.titles, e.Title)
	s.lines = append(s.lines, e.Lines...)
	return nil
}

func TestTasksSendAlerts(t *testing.T) {
	ref := func(sys, inst, id string) core.SourceRef { return core.SourceRef{System: sys, Instance: inst, ID: id} }
	due := time.Now().AddDate(0, 0, -30)
	inv := &core.Inventory{
		Sources: []core.SourceInfo{{Name: "main", Kind: core.KindBilling, OK: true}, {Name: "eu", Kind: core.KindPanel, OK: true}},
		Services: []core.Service{
			{Ref: ref("clientxcms", "main", "1"), Status: core.StatusActive, DueDate: due},
			{Ref: ref("clientxcms", "main", "2"), Status: core.StatusActive, DueDate: due}},
		Servers: []core.Server{{Ref: ref("pterodactyl", "eu", "9"), Suspended: true}},
		Links:   []core.Link{{Service: ref("clientxcms", "main", "1"), Server: ref("pterodactyl", "eu", "9"), Method: core.LinkExternalID}},
	}
	c := &Config{ReportsDir: t.TempDir(), Inventory: &Spec{Schedule: "every 15m"},
		Overdue: &OverdueSpec{Spec: Spec{Schedule: "daily 09:00"}, Policy: overdue.Policy{MaxPerRun: 1, AbortAbove: 1}}}
	if err := c.validate(); err != nil {
		t.Fatal(err)
	}
	if !c.SavesInventory() {
		t.Error("the inventory task saves the inventory")
	}
	scheduler := func(out *sink, oneShot bool) *Scheduler {
		m := &alert.Monitor{Notifiers: []alert.Notifier{out}}
		list, err := Build(c, Deps{Store: memory.New(), Collect: func(context.Context) *core.Inventory { return inv },
			Resolve: func(string) (any, bool) { return nil, false }, Alerts: m, OneShot: oneShot})
		if err != nil {
			t.Fatal(err)
		}
		list = append(list, Task{Name: "broken", Schedule: every{time.Hour}, Run: func(context.Context) (string, error) { return "", errors.New("boom") }})
		return &Scheduler{Store: memory.New(), Tasks: list, Alerts: m}
	}
	ctx := context.Background()

	// The inventory feeds the monitor, which reports a problem once.
	out := &sink{}
	s := scheduler(out, false)
	s.RunNow(ctx, NameInventory)
	s.RunNow(ctx, NameInventory)
	if len(out.titles) != 1 || !strings.Contains(out.lines[0], "D01") {
		t.Fatalf("inventory alerts: %q %q", out.titles, out.lines)
	}

	// A single run from the command line reports failures only.
	out = &sink{}
	s = scheduler(out, true)
	s.RunNow(ctx, NameInventory)
	if len(out.titles) != 0 {
		t.Fatalf("one-shot inventory: %q", out.titles)
	}
	s.RunNow(ctx, "broken")
	if len(out.titles) != 1 || !strings.Contains(out.titles[0], "task.broken") || !strings.Contains(strings.Join(out.lines, "\n"), "boom") {
		t.Fatalf("failed task: %q %q", out.titles, out.lines)
	}

	// The circuit breaker is not an error, but needs a human.
	out = &sink{}
	s = scheduler(out, false)
	if _, err := s.RunNow(ctx, NameOverdue); err != nil {
		t.Fatal(err)
	}
	if len(out.titles) != 1 || !strings.Contains(strings.Join(out.lines, "\n"), "abort_above") {
		t.Fatalf("circuit breaker: %q %q", out.titles, out.lines)
	}
}

// What takes hours without touching the sources must not stop the others.
func TestLoopGoesOnDuringALongTask(t *testing.T) {
	clk := &fakeClock{now: time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	end, begun, reads := make(chan struct{}), make(chan struct{}, 10), 0
	long := func(ctx context.Context) (string, error) {
		begun <- struct{}{}
		<-end
		return "", nil
	}
	s := &Scheduler{Store: memory.New(), Now: clk.Now, After: clk.After, Tasks: []Task{
		{Name: "long", Schedule: every{time.Hour}, Long: true, Run: long},
		{Name: "read", Schedule: every{15 * time.Minute}, Run: func(context.Context) (string, error) {
			if reads++; reads == 5 {
				<-begun
			}
			if reads == 20 {
				close(end)
				cancel()
			}
			return "", nil
		}},
	}}
	s.Loop(ctx)
	if reads != 20 || len(begun) != 0 {
		t.Fatalf("%d readings, %d more long runs", reads, len(begun))
	}
}
