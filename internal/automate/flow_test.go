package automate

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// hands is an Actions that only remembers.
type hands struct {
	orders []Order
	state  map[string]string
	drops  []string
	fail   error
}

func (h *hands) Do(_ context.Context, o Order) error {
	if h.fail != nil {
		return h.fail
	}
	h.orders = append(h.orders, o)
	if h.state == nil {
		h.state = map[string]string{}
	}
	h.state[o.ID] = StepAsked
	if o.Auto {
		h.state[o.ID] = StepRunning
	}
	return nil
}

func (h *hands) Outcome(_ context.Context, id string) (string, error) {
	if s, ok := h.state[id]; ok {
		return s, nil
	}
	return StepUnknown, nil
}

func (h *hands) Drop(_ context.Context, id, _ string) error {
	h.drops = append(h.drops, id)
	h.state[id] = StepRefused
	return nil
}

func (h *hands) JobName(_ context.Context, target string) string {
	if target == "org.a.x/save" {
		return "Outil : Copie"
	}
	return ""
}

func (h *hands) settle(state string) { h.state[h.orders[len(h.orders)-1].ID] = state }

const srv = "p:eu:11"

func flowBench(t *testing.T, r Rule) (*bench, *hands) {
	b := newBench(t)
	h := &hands{}
	b.e.Actions = h
	b.inv = &core.Inventory{CollectedAt: b.now, Servers: []core.Server{{Ref: core.SourceRef{System: "p", Instance: "eu", ID: "11"}, Name: "survie"}},
		Services: []core.Service{{Ref: core.SourceRef{System: "c", Instance: "main", ID: "5"}, Name: "offre"}}}
	r.Channels = []string{"mail"}
	b.rule(r)
	return b, h
}

// mem gives a new reading of the server.
func (b *bench) mem(after time.Duration, v float64) {
	b.now = b.now.Add(after)
	b.samples = []Sample{{Ref: srv, Name: "survie", Metric: "server_memory_percent", Value: v, At: b.now, Server: true}}
	b.e.Pass(context.Background())
}

func (b *bench) flows() []Flow {
	f, _ := b.st.AutomationFlows(context.Background(), "", "", time.Time{}, 100)
	return f
}

func restartRule() Rule {
	return Rule{Trigger: "server_memory", Threshold: 95, Then: []Step{{Do: DoRestart, Auto: true}, {Do: DoWait, Minutes: 10}, {Do: DoCheck}, {Do: DoMessage, Text: "toujours plein"}}}
}

func TestStepsInOrder(t *testing.T) {
	b, h := flowBench(t, restartRule())
	b.mem(0, 97)
	if len(h.orders) != 1 || h.orders[0].Target != srv || !h.orders[0].Auto || h.orders[0].Name != "survie" {
		t.Fatalf("orders %+v", h.orders)
	}
	b.got = nil
	b.mem(time.Minute, 97)
	if f := b.flows()[0]; f.current() != 0 {
		t.Fatalf("went on before the restart ended: %+v", f)
	}
	h.settle(StepDone)
	b.mem(time.Minute, 97) // the wait starts
	b.mem(9*time.Minute, 97)
	b.want()
	b.restart() // Cairn restarts in the middle of the wait
	b.e.Actions = h
	b.mem(2*time.Minute, 97)
	b.want("mail|Règle|survie : mémoire 97 % (seuil 95 %)/toujours plein")
	if f := b.flows()[0]; f.State != FlowDone || len(h.orders) != 1 {
		t.Fatalf("%+v, %d orders", f, len(h.orders))
	}

	// Solved by the restart: the rest is not done.
	b, h = flowBench(t, restartRule())
	b.mem(0, 97)
	h.settle(StepDone)
	b.mem(time.Minute, 97)
	b.got = nil
	b.mem(10*time.Minute, 30)
	b.want()
	if f := b.flows()[0]; f.State != FlowDone || f.Steps[3].State != "" {
		t.Fatalf("%+v", f)
	}
}

// A work of an extension may be told what it is about, and waited for.
func TestStepJobArgs(t *testing.T) {
	b, h := flowBench(t, Rule{Trigger: "server_memory", Threshold: 95, Then: []Step{{Do: DoJob, Target: "org.a.x/save", Args: `{"what":"{objet}","n":1}`, Wait: true, Auto: true}}})
	b.mem(0, 97)
	if len(h.orders) != 1 || h.orders[0].Args != `{"what":"p:eu:11","n":1}` || !h.orders[0].Wait {
		t.Fatalf("orders %+v", h.orders)
	}
	b.got = nil
	h.settle(StepFailed)
	b.mem(time.Minute, 97)
	b.want("mail|Règle|survie : mémoire 97 % (seuil 95 %)/Suite arrêtée : Lancer un travail d'une extension Outil : Copie : échec")
	r := Rule{Name: "x", Mode: On, Trigger: "server_memory", Threshold: 95, Then: []Step{{Do: DoRestart, Wait: true}}}
	if err := r.Check(); err != nil || r.Then[0].Wait {
		t.Errorf("only a job is waited for: %+v, %v", r.Then, err)
	}
}

func TestStepsStopOnTrouble(t *testing.T) {
	for state, want := range map[string]string{StepFailed: FlowFailed, StepUnknown: FlowFailed, StepRefused: FlowStopped} {
		b, h := flowBench(t, restartRule())
		b.mem(0, 97)
		h.settle(state)
		for range 5 {
			b.mem(time.Minute, 97)
		}
		if f := b.flows()[0]; f.State != want || f.Steps[1].State != "" || len(h.orders) != 1 {
			t.Errorf("%s: %+v", state, f)
		}
	}
	// A cut between the state and the order: nothing is ordered again.
	b, h := flowBench(t, restartRule())
	b.mem(0, 97)
	delete(h.state, h.orders[0].ID)
	b.restart()
	b.e.Actions = h
	b.mem(time.Minute, 97)
	if f := b.flows()[0]; f.State != FlowFailed || f.Steps[0].State != StepUnknown || len(h.orders) != 1 {
		t.Errorf("after a cut: %+v", f)
	}
	b, h = flowBench(t, restartRule())
	h.fail = errors.New("no")
	b.mem(0, 97)
	b.mem(time.Minute, 97)
	if f := b.flows()[0]; f.State != FlowFailed || f.Steps[0].State != StepFailed {
		t.Errorf("not started: %+v", f)
	}
	// Away for too long: what was due is not done late.
	b, h = flowBench(t, Rule{Trigger: "server_memory", Threshold: 95, Then: []Step{{Do: DoWait, Minutes: 5}, {Do: DoRestart, Auto: true}}})
	b.mem(0, 97)
	b.mem(3*time.Hour, 97)
	if f := b.flows()[0]; f.State != FlowStopped || len(h.orders) != 0 {
		t.Errorf("late: %+v, %d orders", f, len(h.orders))
	}
}

func TestStepsAskAPerson(t *testing.T) {
	r := restartRule()
	r.Then = []Step{{Do: DoRestart}, {Do: DoMessage, Text: "fait"}}
	b, h := flowBench(t, r)
	b.mem(0, 97)
	if len(h.orders) != 1 || h.orders[0].Auto {
		t.Fatalf("orders %+v", h.orders)
	}
	if len(b.got) != 2 || !strings.Contains(strings.Join(b.got, "\n"), "Accord demandé dans Cairn") {
		t.Fatalf("sent %q", b.got)
	}
	b.got = nil
	b.mem(26*time.Hour, 97) // answered the next day
	h.settle(StepDone)
	b.mem(time.Minute, 97)
	b.want("mail|Règle|survie : mémoire 97 % (seuil 95 %)/fait")

	// Paused meanwhile: the question is taken back.
	b, h = flowBench(t, r)
	b.mem(0, 97)
	rules, _ := b.st.AutomationRules(context.Background())
	rules[0].Mode = Off
	b.st.SaveAutomationRule(context.Background(), rules[0])
	b.mem(time.Minute, 97)
	if f := b.flows()[0]; f.State != FlowStopped || len(h.drops) != 1 {
		t.Errorf("paused: %+v, %v", f, h.drops)
	}
	// Stopped by a person.
	b, h = flowBench(t, r)
	b.mem(0, 97)
	f := b.flows()[0]
	if err := b.e.StopFlow(context.Background(), f, "keny"); err != nil || len(h.drops) != 1 {
		t.Fatal(err, h.drops)
	}
	if err := b.e.StopFlow(context.Background(), f, "keny"); !errors.Is(err, store.ErrConflict) {
		t.Errorf("stopped twice: %v", err)
	}
	b.mem(time.Minute, 97)
	if f := b.flows()[0]; f.State != FlowStopped || !strings.Contains(f.Note, "keny") {
		t.Errorf("%+v", f)
	}
}

func TestStepsElseAndObserve(t *testing.T) {
	r := Rule{Trigger: "server_memory", Threshold: 95, Conds: []Cond{{"hours", "22:00-07:00"}}, Then: []Step{{Do: DoRestart, Auto: true}}, Else: []Step{{Do: DoRestart}}}
	b, h := flowBench(t, r) // 10:00
	b.mem(0, 97)
	b.mem(time.Minute, 97)
	if len(h.orders) != 1 || h.orders[0].Auto || !b.flows()[0].Else {
		t.Fatalf("by day: %+v", h.orders)
	}
	b, h = flowBench(t, r)
	b.mem(13*time.Hour, 97)
	if len(h.orders) != 1 || !h.orders[0].Auto {
		t.Fatalf("by night: %+v", h.orders)
	}
	r.Mode = Observe
	b, h = flowBench(t, r)
	b.mem(0, 97)
	b.mem(13*time.Hour, 97)
	if len(h.orders) != 0 || len(b.flows()) != 0 || len(b.got) != 0 {
		t.Fatal("only observing, yet it did something")
	}
	if x := b.runs(); len(x) != 1 || !strings.Contains(x[0].Lines[0], "Aurait fait pour survie") || !strings.Contains(x[0].Lines[0], "redémarrer le serveur survie après l'accord d'une personne") {
		t.Errorf("runs %+v", x)
	}
}

// A rule that would act for ever is stopped.
func TestStepLimits(t *testing.T) {
	r := Rule{Trigger: "server_memory", Threshold: 95, Pause: 60, PerDay: 3, Then: []Step{{Do: DoRestart, Auto: true}}}
	b, h := flowBench(t, r)
	cycle := func(after time.Duration) { // full, restarted, fine
		b.mem(after, 97)
		if len(h.orders) > 0 && h.state[h.orders[len(h.orders)-1].ID] == StepRunning {
			h.settle(StepDone)
		}
		b.mem(time.Minute, 10)
	}
	cycle(0)
	cycle(10 * time.Minute)
	if len(h.orders) != 1 {
		t.Fatalf("%d orders without a pause", len(h.orders))
	}
	if f := b.flows()[0]; f.State != FlowStopped || f.Steps[0].State != StepHeld {
		t.Errorf("%+v", f)
	}
	for range 6 {
		cycle(2 * time.Hour)
	}
	if len(h.orders) != 3 {
		t.Errorf("%d orders in a day", len(h.orders))
	}
	// Another rule on the same server shares the limits.
	r.ID, r.Channels = "r2", []string{"mail"}
	b.rule(r)
	cycle(2 * time.Hour)
	if len(h.orders) != 3 {
		t.Errorf("%d orders with two rules", len(h.orders))
	}
	cycle(24 * time.Hour)
	if len(h.orders) != 4 {
		t.Errorf("%d orders the next day", len(h.orders))
	}

	// After three failures, a person is asked.
	r.ID, r.PerDay = "", 20
	b, h = flowBench(t, r)
	for range 4 {
		b.mem(2*time.Hour, 97)
		if o := h.orders[len(h.orders)-1]; o.Auto {
			h.settle(StepFailed)
		}
		b.mem(time.Minute, 10)
	}
	if len(h.orders) != 4 || !h.orders[2].Auto || h.orders[3].Auto {
		t.Errorf("orders %+v", h.orders)
	}
}

// Many servers at once: an outage, not servers to restart.
func TestStepsOnAnOutage(t *testing.T) {
	b, h := flowBench(t, Rule{Trigger: "server_memory", Threshold: 95, Then: []Step{{Do: DoRestart, Auto: true}}})
	for i := range 6 {
		b.samples = append(b.samples, Sample{Ref: fmt.Sprint("p:eu:", i), Name: fmt.Sprint("s", i), Metric: "server_memory_percent", Value: 99, At: b.now, Server: true})
	}
	b.e.Pass(context.Background())
	if len(h.orders) != 0 || len(b.flows()) != 0 || len(b.got) != 1 || !strings.Contains(b.got[0], "Aucune étape lancée") {
		t.Errorf("%d orders, sent %q", len(h.orders), b.got)
	}
}

func TestStepsOnEvents(t *testing.T) {
	b, h := flowBench(t, Rule{Trigger: protocol.EventServiceSuspended, Then: []Step{{Do: DoUnsuspend}}})
	b.e.Publish(event(protocol.EventServiceSuspended, `{"ref":"c:main:5","name":"offre"}`))
	b.e.Pass(context.Background())
	if len(h.orders) != 1 || h.orders[0].Target != "c:main:5" || h.orders[0].Do != DoUnsuspend {
		t.Fatalf("%+v", h.orders)
	}
	// The same event again while the question waits.
	b.e.Publish(event(protocol.EventServiceSuspended, `{"ref":"c:main:5","name":"offre"}`))
	b.e.Pass(context.Background())
	if len(h.orders) != 1 || len(b.flows()) != 1 {
		t.Errorf("asked twice: %+v", h.orders)
	}
	// Its target is gone.
	b.e.Publish(event(protocol.EventServiceSuspended, `{"ref":"c:main:99","name":"x"}`))
	b.e.Pass(context.Background())
	if len(h.orders) != 1 || b.flows()[0].State != FlowStopped {
		t.Errorf("acted on nothing: %+v", h.orders)
	}
}

func TestStepsRefused(t *testing.T) {
	for name, r := range map[string]Rule{
		"unknown":              {Then: []Step{{Do: "rm"}}},
		"suspend alone":        {Then: []Step{{Do: DoSuspend, Target: "c:main:5", Auto: true}}},
		"nothing to act on":    {Trigger: "machine_memory", Then: []Step{{Do: DoRestart}}},
		"service for a server": {Then: []Step{{Do: DoSuspend}}},
		"job without name":     {Then: []Step{{Do: DoJob}}},
		"bad args":             {Then: []Step{{Do: DoJob, Target: "a/b", Args: "{"}}},
		"no text":              {Then: []Step{{Do: DoMessage}}},
		"no wait":              {Then: []Step{{Do: DoWait}}},
		"check on event":       {Trigger: protocol.EventServerCreated, Then: []Step{{Do: DoCheck}}},
		"too many":             {Then: slices.Repeat([]Step{{Do: DoCheck}}, 9)},
		"else without cond":    {Else: []Step{{Do: DoCheck}}},
		"pause":                {Pause: 1, Then: []Step{{Do: DoRestart}}},
		"per day":              {PerDay: 100, Then: []Step{{Do: DoRestart}}},
		"hours":                {Conds: []Cond{{"hours", "la nuit"}}},
	} {
		r.Name, r.Mode, r.Threshold = "x", On, 90
		if r.Trigger == "" {
			r.Trigger = "server_memory"
		}
		if r.Check() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The other steps were taken: no message announced the problem, so none
// says that it lasts, nor that it is over.
func TestElseIsNotAnnounced(t *testing.T) {
	b := newBench(t)
	b.rule(Rule{Trigger: "machine_memory", Threshold: 90, Repeat: 1, Resolved: true, Conds: []Cond{{"hours", "22:00-07:00"}}, Else: []Step{{Do: DoMessage, Text: "rien d'urgent"}}})
	b.ram(0, 95)
	b.got = nil
	b.ram(2*time.Hour, 95)
	for range 5 {
		b.ram(5*time.Minute, 10)
	}
	b.want()
}

// A backup asked for and then approved goes on although the rule is paused
// meanwhile, and does not hold back the restart that follows it.
func TestBackupThenRestart(t *testing.T) {
	r := restartRule()
	r.Then = []Step{{Do: DoBackup}, {Do: DoRestart, Auto: true}}
	b, h := flowBench(t, r)
	b.mem(0, 97)
	if len(h.orders) != 1 || h.orders[0].Do != DoBackup || h.orders[0].Auto {
		t.Fatalf("orders %+v", h.orders)
	}
	h.settle(StepRunning)
	b.mem(time.Minute, 97)
	if f := b.flows()[0]; f.Steps[0].State != StepRunning || !f.Steps[0].Asked {
		t.Fatalf("approved: %+v", f)
	}
	h.settle(StepDone)
	b.mem(time.Minute, 97)
	if len(h.orders) != 2 || h.orders[1].Do != DoRestart {
		t.Fatalf("the restart was held: %+v", b.flows()[0])
	}

	b, h = flowBench(t, r)
	b.mem(0, 97)
	h.settle(StepRunning)
	rules, _ := b.st.AutomationRules(context.Background())
	rules[0].Mode = Off
	b.st.SaveAutomationRule(context.Background(), rules[0])
	b.mem(time.Minute, 97)
	if f := b.flows()[0]; f.State != FlowRunning || len(h.drops) != 0 {
		t.Errorf("taken back while under way: %+v, %v", f, h.drops)
	}
	h.settle(StepDone)
	b.mem(time.Minute, 97)
	if f := b.flows()[0]; f.State != FlowStopped || f.Steps[0].State != StepDone || len(h.orders) != 1 {
		t.Errorf("after the backup: %+v", f)
	}

	// Two backups in a row do wait.
	r.Then = []Step{{Do: DoBackup, Auto: true}, {Do: DoBackup, Auto: true}}
	b, h = flowBench(t, r)
	b.mem(0, 97)
	h.settle(StepDone)
	b.mem(time.Minute, 97)
	if f := b.flows()[0]; len(h.orders) != 1 || f.Steps[1].State != StepHeld {
		t.Errorf("no pause: %+v", f)
	}
}
