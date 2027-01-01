package automate

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

type bench struct {
	t       *testing.T
	st      *MemoryRules
	e       *Engine
	now     time.Time
	inv     *core.Inventory
	samples []Sample
	got     []string // "channel|title|lines"
	fail    map[string]bool
}

func newBench(t *testing.T) *bench {
	b := &bench{t: t, st: &MemoryRules{}, now: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC), fail: map[string]bool{}} // a Monday
	b.restart()
	return b
}

func (b *bench) restart() {
	b.e = &Engine{Store: b.st, Now: func() time.Time { return b.now }, Logf: b.t.Logf,
		Inventory: func(context.Context) (*core.Inventory, error) {
			if b.inv == nil {
				return nil, store.ErrNotFound
			}
			return b.inv, nil
		},
		Samples:  func(context.Context) ([]Sample, error) { return b.samples, nil },
		Channels: func() []string { return []string{"discord", "mail"} },
		Send: func(_ context.Context, ch string, m Message) error {
			if b.fail[ch] {
				return errors.New("refused")
			}
			b.got = append(b.got, ch+"|"+m.Title+"|"+strings.Join(m.Lines, "/"))
			return nil
		}}
}

func (b *bench) rule(r Rule) {
	b.t.Helper()
	if r.Name == "" {
		r.Name = "Règle"
	}
	if r.Mode == "" {
		r.Mode = On
	}
	if r.ID == "" {
		r.ID = "r1"
	}
	if err := r.Check(); err != nil {
		b.t.Fatal(err)
	}
	if err := b.st.SaveAutomationRule(context.Background(), r); err != nil {
		b.t.Fatal(err)
	}
}

// ram moves the clock and gives a new reading.
func (b *bench) ram(after time.Duration, v float64) {
	b.now = b.now.Add(after)
	b.samples = []Sample{{Ref: "proxmox:pve:n1", Name: "n1", Metric: "memory_percent", Value: v, At: b.now}}
	b.e.Pass(context.Background())
}

func (b *bench) want(list ...string) {
	b.t.Helper()
	if !slices.Equal(b.got, list) {
		b.t.Errorf("sent %q\nwant %q", b.got, list)
	}
	b.got = nil
}

func (b *bench) runs() []Run {
	r, _ := b.st.AutomationRuns(context.Background(), "", "", 100)
	return r
}

func TestMemoryTooHigh(t *testing.T) {
	b := newBench(t)
	b.rule(Rule{Name: "RAM trop haute", Trigger: "machine_memory", Threshold: 90, Minutes: 10, Resolved: true, Repeat: 1, Channels: []string{"discord"}, Note: "regarder"})
	b.ram(0, 95)
	b.ram(5*time.Minute, 96)
	b.want() // not long enough
	b.ram(2*time.Minute, 50)
	b.ram(time.Minute, 95) // starts again from zero
	b.ram(9*time.Minute, 95)
	b.want()
	b.ram(time.Minute, 95.4)
	b.want("discord|RAM trop haute|n1 : mémoire 95,4 % (seuil 90 %), depuis 10 min/À faire : regarder")
	b.ram(5*time.Minute, 95)
	b.want() // once
	b.ram(time.Minute, 80)
	b.ram(5*time.Minute, 95) // a dip is not an end
	b.ram(5*time.Minute, 80)
	b.want()
	for range 6 {
		b.ram(9*time.Minute, 95)
	}
	b.want("discord|RAM trop haute : toujours en cours|n1 : mémoire 95 % (seuil 90 %), depuis 71 min/À faire : regarder")
	b.ram(5*time.Minute, 80)
	b.ram(9*time.Minute, 80)
	b.want()
	b.ram(time.Minute, 80)
	b.want("discord|RAM trop haute : retour à la normale|n1 : mémoire 80 % (seuil 90 %)")
}

func TestReadingsThatSayNothing(t *testing.T) {
	b := newBench(t)
	b.rule(Rule{Trigger: "machine_memory", Threshold: 90, Minutes: 10, Resolved: true})
	b.ram(0, 95)
	// The same reading again and again does not make ten minutes.
	for range 12 {
		b.now = b.now.Add(time.Minute)
		b.e.Pass(context.Background())
	}
	b.want()
	// After a long gap the duration starts again.
	b.ram(10*time.Minute, 95)
	b.want()
	b.ram(9*time.Minute, 95)
	b.ram(time.Minute, 95)
	if len(b.got) != 2 {
		t.Fatalf("sent %q", b.got)
	}
	b.got = nil
	// Silence is not a return to normal.
	b.samples[0].Value, b.samples[0].At = 10, b.now.Add(time.Second)
	b.now = b.now.Add(time.Hour)
	b.e.Pass(context.Background())
	b.samples = nil
	b.e.Pass(context.Background())
	b.want()
}

func TestRestartRepeatsNothing(t *testing.T) {
	b := newBench(t)
	b.rule(Rule{Trigger: "machine_memory", Threshold: 90, Channels: []string{"mail"}, Resolved: true})
	b.ram(0, 95)
	b.want("mail|Règle|n1 : mémoire 95 % (seuil 90 %)")
	b.restart()
	b.ram(time.Minute, 95)
	b.want()
	b.ram(time.Minute, 10)
	b.want("mail|Règle : retour à la normale|n1 : mémoire 10 % (seuil 90 %)")
}

func TestObservePauseAndEdit(t *testing.T) {
	b := newBench(t)
	r := Rule{Trigger: "machine_memory", Threshold: 90, Mode: Observe}
	b.rule(r)
	b.ram(0, 95)
	b.want()
	if x := b.runs(); len(x) != 1 || x[0].Status != Observed {
		t.Fatalf("runs %+v", x)
	}
	r.Mode, r.Version = Off, 1
	b.rule(r)
	b.ram(time.Minute, 95)
	b.want()
	// Turned on for good: what was only observed is told.
	r.Mode, r.Version = On, 2
	b.rule(r)
	b.ram(time.Minute, 95)
	if len(b.got) != 2 {
		t.Fatalf("sent %q", b.got)
	}
	b.got = nil
	// Another name does not tell it again; another threshold does.
	r.Name, r.Version = "Autre", 3
	b.rule(r)
	b.ram(time.Minute, 95)
	b.want()
	r.Threshold, r.Version = 80, 4
	b.rule(r)
	b.ram(time.Minute, 95)
	if len(b.got) != 2 {
		t.Fatalf("sent %q", b.got)
	}
}

func TestChannelThatFails(t *testing.T) {
	b := newBench(t)
	b.rule(Rule{Trigger: "machine_memory", Threshold: 90})
	b.fail["discord"] = true
	b.ram(0, 95)
	b.want("mail|Règle|n1 : mémoire 95 % (seuil 90 %)")
	// Cairn stops: the message still owed is sent at the next start, and
	// only where it is missing.
	b.restart()
	b.fail["discord"] = false
	b.ram(time.Minute, 95)
	b.want("discord|Règle|n1 : mémoire 95 % (seuil 90 %)")
	if x := b.runs(); len(x) != 1 || x[0].Status != Sent || !slices.Equal(x[0].SentTo, []string{"mail", "discord"}) {
		t.Fatalf("runs %+v", x)
	}
	// Never works: given up, and said.
	b.rule(Rule{ID: "r2", Trigger: "machine_memory", Threshold: 80, Channels: []string{"discord"}})
	b.fail["discord"] = true
	for range 5 { // a pass for each event would use them all at once
		b.ram(time.Second, 95)
	}
	if x, _ := b.st.AutomationRuns(context.Background(), "r2", "", 10); len(x) != 1 || x[0].Status != Pending || x[0].Tries != 1 {
		t.Fatalf("tries not spaced: %+v", x)
	}
	for range 55 {
		b.ram(time.Minute, 95)
	}
	x, _ := b.st.AutomationRuns(context.Background(), "r2", "", 10)
	if len(x) != 1 || x[0].Status != Failed || x[0].Tries != maxTries {
		t.Fatalf("runs %+v", x)
	}
	b.e.Channels = func() []string { return nil }
	b.rule(Rule{ID: "r3", Trigger: "machine_memory", Threshold: 70})
	b.ram(time.Minute, 95)
	if x, _ = b.st.AutomationRuns(context.Background(), "r3", "", 10); len(x) != 1 || x[0].Status != Failed {
		t.Fatalf("no channel: %+v", x)
	}
}

func event(typ, data string) protocol.Event {
	return protocol.Event{ID: typ + data, Type: typ, Data: []byte(data)}
}

func TestEvents(t *testing.T) {
	b := newBench(t)
	b.inv = &core.Inventory{Servers: []core.Server{{Ref: core.SourceRef{System: "p", Instance: "eu", ID: "11"}, Name: "survie"}}}
	ch := []string{"mail"}
	b.rule(Rule{ID: "a", Name: "Copie", Trigger: protocol.EventBackupFailed, Channels: ch})
	b.rule(Rule{ID: "b", Name: "Grave", Trigger: protocol.EventDriftDetected, Severity: "medium", Channels: ch})
	b.rule(Rule{ID: "c", Name: "Test", Trigger: protocol.EventServerCreated, NameHas: "TEST", Channels: ch})
	b.e.Publish(event(protocol.EventBackupFailed, `{"ref":"w:w:b4","target":"p:eu:11"}`),
		event(protocol.EventDriftDetected, `{"code":"D01","severity":"high","message":"grave"}`),
		event(protocol.EventDriftDetected, `{"code":"D09","severity":"low","message":"petit"}`),
		event(protocol.EventServerCreated, `{"ref":"p:eu:1","name":"test-1"}`), event(protocol.EventServerCreated, `{"ref":"p:eu:2","name":"client"}`))
	b.e.Pass(context.Background())
	b.want("mail|Copie|survie : w:w:b4", "mail|Grave|D01 grave", "mail|Test|test-1")
	b.e.Pass(context.Background())
	b.want()
	// A flood is held back, not sent.
	for range maxPerHour + 3 {
		b.e.Publish(event(protocol.EventBackupFailed, `{"ref":"w:w:b4"}`))
		b.e.Pass(context.Background())
	}
	if len(b.got) != maxPerHour-1 {
		t.Errorf("%d messages sent", len(b.got))
	}
	if b.runs()[0].Status != Held {
		t.Error("the history does not say it was held")
	}
}

func TestInventoryStates(t *testing.T) {
	b := newBench(t)
	node := core.Node{Ref: core.SourceRef{System: "proxmox", Instance: "pve", ID: "n1"}, Name: "n1", Status: "online"}
	read := func(ok bool, status string, after time.Duration) {
		b.now = b.now.Add(after)
		b.inv = &core.Inventory{CollectedAt: b.now, Sources: []core.SourceInfo{{Name: "pve", System: "proxmox", OK: ok}}}
		if ok {
			node.Status = status
			b.inv.Nodes = []core.Node{node}
		}
		b.e.Publish(event(protocol.EventInventoryUpdated, `{}`))
		b.e.Pass(context.Background())
	}
	b.rule(Rule{ID: "n", Name: "Machine", Trigger: "node_down", Resolved: true, Channels: []string{"mail"}})
	b.rule(Rule{ID: "s", Name: "Source", Trigger: "source_down", Minutes: 30, Channels: []string{"mail"}})
	read(true, "online", 0)
	b.want()
	read(true, "offline", 15*time.Minute)
	b.want("mail|Machine|n1 : arrêtée")
	read(false, "", 15*time.Minute) // the hypervisor is silent: nothing is known of n1
	read(false, "", 15*time.Minute)
	b.want()
	read(false, "", 15*time.Minute)
	b.want("mail|Source|pve : ne répond plus, depuis 30 min")
	read(true, "offline", 15*time.Minute)
	b.want()
	read(true, "online", 15*time.Minute)
	b.want("mail|Machine : retour à la normale|n1 : en marche")
}

func TestSilentMachine(t *testing.T) {
	b := newBench(t)
	b.rule(Rule{Trigger: "machine_silent", Minutes: 0, Channels: []string{"mail"}})
	b.samples = []Sample{{Ref: "agent::1", Name: "n1", Metric: "cpu_percent", Value: 3, At: b.now.Add(-time.Hour)}}
	b.e.Pass(context.Background()) // Cairn just started: it may be the one that was away
	b.want()
	b.now = b.now.Add(16 * time.Minute)
	b.e.Pass(context.Background())
	b.want("mail|Règle|n1 : aucune mesure depuis 76 min")
}

// Measures come every five minutes: one that is missing is neither a
// silence nor a new start.
func TestMissedMeasure(t *testing.T) {
	b := newBench(t)
	b.rule(Rule{ID: "mem", Name: "RAM", Trigger: "machine_memory", Threshold: 90, Minutes: 15, Channels: []string{"mail"}})
	b.rule(Rule{ID: "mute", Name: "Muette", Trigger: "machine_silent", Channels: []string{"mail"}})
	b.ram(0, 95)
	b.ram(5*time.Minute, 95)
	for range 9 {
		b.now = b.now.Add(time.Minute)
		b.e.Pass(context.Background())
	}
	b.want()
	b.ram(time.Minute, 95) // ten minutes after the last one
	b.want("mail|RAM|n1 : mémoire 95 % (seuil 90 %), depuis 15 min")
	b.now = b.now.Add(15 * time.Minute)
	b.e.Pass(context.Background())
	b.want("mail|Muette|n1 : aucune mesure depuis 15 min")
}

func TestFromUsage(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	v := func(x float64) *float64 { return &x }
	ref := func(id string) core.SourceRef { return core.SourceRef{System: "proxmox", Instance: "pve", ID: id} }
	st := usageStore{
		{Ref: ref("pve1"), Kind: core.UsageNode, Name: "pve1", At: now, CPU: v(12), Memory: v(93), Disk: v(40), CPUTemp: v(61), DiskTemp: v(38)},
		{Ref: ref("100"), Kind: core.UsageVM, Name: "eu1", Host: "pve1", At: now.Add(-time.Hour), CPU: v(5), Memory: v(99)},
		{Ref: ref("101"), Kind: core.UsageContainer, Name: "web", Host: "pve1", At: now.Add(-time.Hour), Memory: v(20)},
		{Ref: ref("storage/pve1/local"), Kind: core.UsageStorage, Name: "local", Host: "pve1", At: now.Add(-time.Hour), Disk: v(91)},
		{Ref: core.SourceRef{System: "pterodactyl", Instance: "eu", ID: "1"}, Kind: core.UsageServer, Name: "survie", At: now, CPU: v(100)},
	}
	list, err := FromUsage(st, func() time.Time { return now })(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range list {
		if !slices.Contains(UsageMetrics, s.Metric) {
			t.Errorf("%s is not announced", s.Metric)
		}
		got = append(got, s.Name+" "+s.Metric)
	}
	want := []string{"pve1 memory_percent", "pve1 cpu_percent", "pve1 disk_percent", "pve1 temperature_c", "pve1 disk_temperature_c", "eu1 (pve1) cpu_percent", "web (pve1) memory_percent", "local (pve1) disk_percent", "survie server_cpu_percent"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}

	// Silence: the storage is no machine, and the container was removed.
	inv := &core.Inventory{CollectedAt: now, Sources: []core.SourceInfo{{Name: "pve", OK: true}},
		Nodes: []core.Node{{Ref: ref("pve1")}}, VMs: []core.VM{{Ref: ref("100")}}}
	tr, _ := TriggerByID("machine_silent")
	silent := func() (out []string) {
		facts, _ := facts(&Rule{}, tr, inv, list, now)
		for _, f := range facts {
			if f.on {
				out = append(out, f.name)
			}
		}
		return
	}
	if got := silent(); !slices.Equal(got, []string{"eu1 (pve1)"}) {
		t.Errorf("silent: %q", got)
	}
	inv.Sources[0].OK = false // nothing says that the container is gone
	if got := silent(); !slices.Equal(got, []string{"eu1 (pve1)", "web (pve1)"}) {
		t.Errorf("silent, source down: %q", got)
	}
}

func TestOffered(t *testing.T) {
	samples := func(context.Context) ([]Sample, error) { return nil, nil }
	for _, x := range []struct {
		e       *Engine
		trigger string
		want    bool
	}{
		{&Engine{}, "node_down", true}, {&Engine{}, "machine_memory", false}, {&Engine{}, "machine_silent", false},
		{&Engine{Samples: samples, Metrics: UsageMetrics}, "machine_memory", true},
		{&Engine{Samples: samples, Metrics: UsageMetrics}, "machine_silent", true},
		{&Engine{Samples: samples, Metrics: UsageMetrics}, "machine_temperature", true},
		{&Engine{Samples: samples, Metrics: []string{"cpu_percent"}}, "machine_temperature", false},
	} {
		tr, _ := TriggerByID(x.trigger)
		if got := x.e.Offered(tr); got != x.want {
			t.Errorf("%s: %v", x.trigger, got)
		}
	}
}

type haltStore struct {
	usageStore
	stops []metrics.Stop
}

func (h haltStore) SaveStops(context.Context, []metrics.Stop) error { return nil }
func (h haltStore) Stops(_ context.Context, since time.Time) (out []metrics.Stop, _ error) {
	for _, s := range h.stops {
		if s.Seen.After(since) {
			out = append(out, s)
		}
	}
	return out, nil
}

// A server that keeps falling is noticed even when it stays off, and only
// for the stops that nobody asked for.
func TestStopsTrigger(t *testing.T) {
	b, h := flowBench(t, Rule{Trigger: "server_stops", Threshold: 3, Resolved: true, Then: []Step{{Do: DoBackup}}})
	ref := core.SourceRef{System: "p", Instance: "eu", ID: "11"}
	st := &haltStore{usageStore: usageStore{{Ref: ref, Kind: core.UsageServer, Name: "survie", At: b.now, SeenUp: b.now}, {Ref: core.SourceRef{System: "p", Instance: "eu", ID: "12"}, Kind: core.UsageServer, Name: "sans date", At: b.now}}}
	stop := func(c core.StopCause) { st.stops = append(st.stops, metrics.Stop{Ref: ref, Seen: b.now, Cause: c}) }
	b.e.Samples, b.e.Metrics = FromUsage(st, func() time.Time { return b.now }), UsageMetrics
	pass := func(after time.Duration) { b.now = b.now.Add(after); b.e.Pass(t.Context()) }
	stop(core.StopUnexpected)
	stop(core.StopAsked)
	stop("")
	pass(time.Hour)
	stop(core.StopUnexpected)
	pass(time.Hour)
	b.want()
	stop(core.StopUnexpected)
	pass(time.Hour)
	b.want("mail|Règle|survie : arrêté sans demande 3 fois en 24 h (seuil 3)", "mail|Règle|survie : arrêté sans demande 3 fois en 24 h (seuil 3)/Accord demandé dans Cairn, page « Demandes à approuver » : Sauvegarder le serveur survie")
	if len(h.orders) != 1 || h.orders[0].Target != srv {
		t.Errorf("orders %+v", h.orders)
	}
	pass(21 * time.Hour) // the first one is a day old
	b.want("mail|Règle : retour à la normale|survie : arrêté sans demande 2 fois en 24 h (seuil 3)")

	tr, _ := TriggerByID("server_stops")
	if l, err := b.e.Objects(t.Context(), tr); err != nil || len(l) != 1 || l[0].Name != "survie" {
		t.Errorf("objects %+v, %v", l, err)
	}
	// A count is no reading: it does not make a silent machine speak.
	st.usageStore[0].Kind = core.UsageVM
	list, _ := b.e.Samples(t.Context())
	tr, _ = TriggerByID("machine_silent")
	for _, f := range first(facts(&Rule{}, tr, nil, list, b.now)) {
		t.Errorf("no measure, yet: %+v", f)
	}
}

func first[A, B any](a A, _ B) A { return a }

type usageStore []metrics.Sample

func (u usageStore) SaveUsage(context.Context, []metrics.Sample) error { return nil }
func (u usageStore) UsageNow(context.Context, time.Time) ([]metrics.Sample, error) {
	return u, nil
}
func (u usageStore) UsageHistory(context.Context, string, time.Time, bool) ([]metrics.Point, error) {
	return nil, nil
}

func TestHours(t *testing.T) {
	b := newBench(t)
	b.rule(Rule{Trigger: "machine_memory", Threshold: 90, From: "12:00", To: "14:00", Channels: []string{"mail"}})
	b.ram(0, 95)
	b.want()
	b.ram(121*time.Minute, 95) // still there when the hours start
	if len(b.got) != 1 {
		t.Errorf("sent %q", b.got)
	}
	at := func(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, time.UTC) }
	night := Rule{From: "22:00", To: "06:00", Days: []int{1}} // Monday night
	for when, want := range map[time.Time]bool{at(14, 23, 0): true, at(15, 5, 59): true, at(15, 6, 0): false, at(14, 5, 0): false, at(15, 23, 0): false, at(14, 12, 0): false} {
		if night.allowed(when) != want {
			t.Errorf("%s: %v", when, !want)
		}
	}
}

func TestCheck(t *testing.T) {
	ok := Rule{Name: "x", Trigger: "machine_memory", Threshold: 90, Mode: On}
	for want, change := range map[error]func(*Rule){
		ErrName: func(r *Rule) { r.Name = " " }, ErrTrigger: func(r *Rule) { r.Trigger = "reboot" }, ErrMode: func(r *Rule) { r.Mode = "apply" },
		ErrThreshold: func(r *Rule) { r.Threshold = 101 }, ErrMinutes: func(r *Rule) { r.Minutes = -1 }, ErrHours: func(r *Rule) { r.From = "08:00" },
		ErrDays: func(r *Rule) { r.Days = []int{7} }, ErrRepeat: func(r *Rule) { r.Repeat = 1000 },
	} {
		r := ok
		change(&r)
		if err := r.Check(); err != want {
			t.Errorf("got %v, want %v", err, want)
		}
	}
	for _, tr := range Triggers {
		if tr.Perm == "" || tr.Label == "" || tr.Event && !slices.Contains(protocol.EventTypes, tr.ID) {
			t.Errorf("trigger %+v", tr)
		}
	}
}

// A preview sends and writes nothing.
func TestPreview(t *testing.T) {
	b := newBench(t)
	b.samples = []Sample{{Ref: "a", Name: "n1", Metric: "memory_percent", Value: 95, At: b.now}, {Ref: "b", Name: "n2", Metric: "memory_percent", Value: 20, At: b.now},
		{Ref: "c", Name: "n3", Metric: "memory_percent", Value: 99, At: b.now.Add(-time.Hour)}}
	p, err := b.e.Preview(context.Background(), Rule{Name: "R", Trigger: "machine_memory", Threshold: 90}, nil, nil)
	if err != nil || p.Match != 1 || len(p.Objects) != 3 || !p.Objects[0].Match || p.Message == nil || p.Message.Lines[0] != "n1 : mémoire 95 % (seuil 90 %)" {
		t.Fatalf("%+v %v", p, err)
	}
	b.want()
	if len(b.runs()) != 0 {
		t.Error("the preview wrote in the history")
	}
}

func TestIssueInPlainWords(t *testing.T) {
	r := Rule{Trigger: protocol.EventDriftDetected}
	name := func(ref string) string {
		if ref == "pterodactyl:eu:11" {
			return "survie-alice"
		}
		return ref
	}
	issue := func(code string) string { return map[string]string{"D11": "Sans sauvegarde récente"}[code] }
	for data, want := range map[string]string{
		`{"code":"D11","message":"raw","target":"pterodactyl:eu:11"}`: "survie-alice : Sans sauvegarde récente",
		`{"code":"D11","message":"raw"}`:                              "Sans sauvegarde récente",
		`{"code":"D99","message":"raw","target":"x"}`:                 "D99 raw",
	} {
		if got, _, ok := r.matches(event(protocol.EventDriftDetected, data), name, issue); !ok || got != want {
			t.Errorf("%s: %q %v, want %q", data, got, ok, want)
		}
	}
}

func TestOpensARunbook(t *testing.T) {
	b := newBench(t)
	var opened []string
	var fail error
	b.e.Open = func(_ context.Context, r Rule, lines []string) (string, string, error) {
		opened = append(opened, r.Runbook+"|"+strings.Join(lines, "/"))
		return "use1", "Mémoire pleine", fail
	}
	r := Rule{Trigger: "machine_memory", Threshold: 90, Runbook: "rb", Repeat: 1, Resolved: true, Channels: []string{"mail"}, Mode: Observe}
	b.rule(r)
	b.ram(0, 95)
	if len(opened) != 0 {
		t.Fatalf("a rule that observes opened %q", opened)
	}
	r.Mode, r.Version = On, 1
	b.rule(r)
	b.ram(time.Minute, 95)
	b.want("mail|Règle|n1 : mémoire 95 % (seuil 90 %)/Procédure à suivre dans Cairn : Mémoire pleine")
	if x := b.runs()[0]; x.Use != "use1" || x.Runbook != "Mémoire pleine" {
		t.Errorf("history %+v", x)
	}
	// Neither a reminder nor the end opens one.
	for range 13 {
		b.ram(5*time.Minute, 95)
	}
	b.ram(time.Minute, 50)
	if len(b.got) != 2 || len(opened) != 1 || opened[0] != "rb|n1 : mémoire 95 % (seuil 90 %)" {
		t.Errorf("opened %q, sent %q", opened, b.got)
	}
	// The message leaves even when the runbook is gone.
	b.got, fail = nil, store.ErrNotFound
	b.ram(time.Minute, 95)
	b.want("mail|Règle|n1 : mémoire 95 % (seuil 90 %)")
	if x := b.runs()[0]; x.Use != "" || x.Runbook != "" {
		t.Errorf("history %+v", x)
	}
}
