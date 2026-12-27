package status

import (
	"context"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

var t0 = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

func ref(system, instance, id string) core.SourceRef {
	return core.SourceRef{System: system, Instance: instance, ID: id}
}

func inventory() *core.Inventory {
	return &core.Inventory{
		CollectedAt: t0,
		Sources: []core.SourceInfo{
			{Name: "eu", System: "pterodactyl", Kind: core.KindPanel, OK: true},
			{Name: "dead", System: "whmcs", Kind: core.KindBilling, Unreachable: true},
			{Name: "refused", System: "clientxcms", Kind: core.KindBilling},
		},
		Customers: []core.Customer{{Email: "alice@example.net"}},
		Nodes: []core.Node{
			{Ref: ref("pterodactyl", "eu", "1"), Name: "Paris", FQDN: "eu1.nodes.example.net"},
			{Ref: ref("pterodactyl", "eu", "2"), Name: "eu2"},
			{Ref: ref("pterodactyl", "eu", "3"), Name: "elsewhere"},
			{Ref: ref("proxmox", "pve", "a"), Name: "a", Status: "online"},
			{Ref: ref("proxmox", "pve", "b"), Name: "b", Status: "offline"},
		},
		VMs: []core.VM{
			{Ref: ref("proxmox", "pve", "100"), Name: "eu1", Status: "running"},
			{Ref: ref("proxmox", "pve", "101"), Name: "eu2", Status: "stopped"},
		},
		Tunnels: []core.Tunnel{
			{Ref: ref("cloudflare", "cf", "t1"), Status: "healthy"}, {Ref: ref("cloudflare", "cf", "t2"), Status: "degraded"},
			{Ref: ref("cloudflare", "cf", "t3"), Status: "down"}, {Ref: ref("cloudflare", "cf", "t4"), Status: "inactive"},
		},
	}
}

func TestMeasure(t *testing.T) {
	inv := inventory()
	for target, want := range map[string]State{
		"manual":                  Operational,
		"source:eu":               Operational,
		"source:dead":             Down,
		"source:refused":          Unknown, // a refused token is not an outage
		"source:gone":             Unknown,
		"node:pterodactyl:eu:1":   Operational, // its VM, by the FQDN
		"node:pterodactyl:eu:2":   Down,
		"node:pterodactyl:eu:3":   Unknown, // no VM: the panel does not tell
		"node:proxmox:pve:a":      Operational,
		"node:proxmox:pve:b":      Down,
		"node:proxmox:pve:c":      Unknown,
		"vm:proxmox:pve:101":      Down,
		"tunnel:cloudflare:cf:t1": Operational,
		"tunnel:cloudflare:cf:t2": Degraded,
		"tunnel:cloudflare:cf:t3": Down,
		"tunnel:cloudflare:cf:t4": Unknown,
	} {
		if got := Measure(target, inv, t0.Add(time.Minute), time.Hour); got != want {
			t.Errorf("%s: %s, want %s", target, got, want)
		}
	}
	if got := Measure("source:eu", inv, t0.Add(2*time.Hour), time.Hour); got != Unknown {
		t.Errorf("old inventory: %s", got)
	}
	if got := Measure("source:eu", nil, t0, time.Hour); got != Unknown {
		t.Errorf("no inventory: %s", got)
	}
}

func TestEvaluateWithNotices(t *testing.T) {
	cs := []Component{{ID: "a", Target: "manual"}, {ID: "b", Target: "source:dead"}}
	end := t0.Add(time.Hour)
	incident := Notice{Kind: KindIncident, Impact: Degraded, Components: []string{"a", "b"}, StartsAt: t0}
	eval := func(at time.Time, ns ...Notice) map[string]State {
		return Evaluate(cs, ns, inventory(), nil, at, time.Hour)
	}
	if got := eval(t0, incident); got["a"] != Degraded || got["b"] != Down {
		t.Errorf("an incident only makes things worse: %v", got)
	}
	closed := incident
	closed.ClosedAt = &t0
	if got := eval(t0, closed); got["a"] != Operational {
		t.Errorf("closed incident: %v", got)
	}
	work := Notice{Kind: KindMaintenance, Components: []string{"b"}, StartsAt: t0, EndsAt: &end}
	if got := eval(t0, work, incident); got["b"] != Maintenance {
		t.Errorf("maintenance in progress: %v", got)
	}
	if got := eval(t0.Add(-time.Minute), work); got["b"] != Down {
		t.Errorf("maintenance not started: %v", got)
	}
}

func TestPhases(t *testing.T) {
	end, early, mid := t0.Add(2*time.Hour), t0.Add(-time.Hour), t0.Add(time.Hour)
	n := Notice{StartsAt: t0, EndsAt: &end}
	for at, want := range map[time.Time]Phase{early: Scheduled, t0: Active, mid: Active, end: Finished} {
		if got := n.Phase(at); got != want {
			t.Errorf("%s: %s, want %s", at, got, want)
		}
	}
	n.ClosedAt = &early
	if n.Phase(mid) != Cancelled {
		t.Error("closed before the start: cancelled")
	}
	n.ClosedAt = &mid
	if n.Phase(mid) != Finished || !n.End().Equal(mid) {
		t.Error("closed early")
	}
}

func TestValidateAndFollow(t *testing.T) {
	known := []Component{{ID: "a"}, {ID: "gone", RemovedAt: &t0}}
	later, past := t0.Add(time.Hour), t0.Add(-time.Hour)
	ok := Notice{Kind: KindIncident, Title: "t", Body: "b", Impact: Down, Stage: Investigating, Components: []string{"a"}, StartsAt: t0}
	if err := ok.Validate(known, t0); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Notice){
		"no title":            func(n *Notice) { n.Title = "" },
		"title on two lines":  func(n *Notice) { n.Title = "a\nb" },
		"no body":             func(n *Notice) { n.Body = "" },
		"removed component":   func(n *Notice) { n.Components = []string{"gone"} },
		"impact":              func(n *Notice) { n.Impact = Maintenance },
		"future incident":     func(n *Notice) { n.StartsAt = later },
		"born resolved":       func(n *Notice) { n.Stage = Resolved },
		"kind":                func(n *Notice) { n.Kind = "x" },
		"maintenance, no end": func(n *Notice) { n.Kind = KindMaintenance },
		"announcement, past":  func(n *Notice) { n.Kind = KindAnnouncement; n.StartsAt = past.Add(-time.Hour); n.EndsAt = &past },
	} {
		n := ok
		change(&n)
		if n.Validate(known, t0) == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	c, err := ok.Follow(Update{At: later, Body: "x", Stage: Resolved}, nil, false)
	if err != nil || c.ClosedAt == nil {
		t.Fatalf("resolving closes: %+v %v", c, err)
	}
	if _, err := ok.Follow(Update{At: later, Body: "x", Stage: Monitoring}, &later, false); err == nil {
		t.Error("an incident has no planned end")
	}
	ok.ClosedAt = &t0
	if _, err := ok.Follow(Update{At: later, Body: "x", Stage: Monitoring}, nil, false); err != ErrClosed {
		t.Errorf("update of a closed incident: %v", err)
	}
	m := Notice{Kind: KindMaintenance, StartsAt: past, EndsAt: &later}
	longer := later.Add(time.Hour)
	if c, err := m.Follow(Update{At: t0, Body: "x"}, &longer, false); err != nil || c.EndsAt == nil || c.ClosedAt != nil {
		t.Errorf("extend a maintenance: %+v %v", c, err)
	}
}

func TestRecordAndUptime(t *testing.T) {
	ctx := context.Background()
	st := &MemoryStatus{}
	rec := func(min int, s State) {
		t.Helper()
		if err := Record(ctx, st, map[string]State{"a": s}, t0.Add(time.Duration(min)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	for m := 0; m < 90; m++ { // 90 min up
		rec(m, Operational)
	}
	for m := 90; m < 100; m++ { // 10 min down
		rec(m, Down)
	}
	for m := 100; m < 160; m++ { // planned work, not counted
		rec(m, Maintenance)
	}
	rec(160, Unknown)
	rec(161, Unknown)
	rec(161, Down)        // same instant, another console: ignored
	rec(400, Operational) // Cairn was off in between: not counted
	rec(401, Operational)
	ps, _ := st.Periods(ctx, time.Time{})
	if len(ps) != 5 {
		t.Fatalf("periods: %+v", ps)
	}
	days := Days(ps, "a", 90, t0.Add(8*time.Hour), time.UTC)
	today := days[89]
	if today.Up != 91*time.Minute || today.Down != 10*time.Minute || today.Maintenance != time.Hour {
		t.Errorf("today: %+v", today)
	}
	if v, ok := Uptime(days); !ok || v != 90.09 {
		t.Errorf("uptime %v %v", v, ok)
	}
	if _, ok := Uptime(Days(ps, "other", 90, t0, time.UTC)); ok {
		t.Error("nothing measured must not give a figure")
	}
	// One second of outage in 90 days must not read 100 %.
	if v, _ := Uptime([]Day{{Up: 90 * 24 * time.Hour, Down: time.Second}}); v >= 100 {
		t.Errorf("rounded up: %v", v)
	}
}

func TestDaysSplitAtLocalMidnight(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Skip(err)
	}
	midnight := time.Date(2026, 12, 13, 0, 0, 0, 0, paris)
	p := Period{Component: "a", State: Down, From: midnight.Add(-time.Hour), To: midnight.Add(2 * time.Hour)}
	days := Days([]Period{p}, "a", 3, midnight.Add(5*time.Hour), paris)
	if days[0].Down != 0 || days[1].Down != time.Hour || days[2].Down != 2*time.Hour {
		t.Errorf("%+v", days)
	}
}

func TestLeak(t *testing.T) {
	inv := inventory()
	for text, want := range map[string]string{
		"Le serveur 203.0.113.10 redémarre.":           "203.0.113.10",
		"Passez par 10.0.0.4:25565, merci":             "10.0.0.4",
		"adresse [2001:db8::1]:443":                    "2001:db8::1",
		"voir https://EU1.nodes.example.net:8080/x":    "EU1.nodes.example.net",
		"Alice@example.net a signalé":                  "Alice@example.net",
		"Maintenance de 22:30 à 23:00, version 1.21.4": "",
		"Écris à support@example.com : merci.":         "",
		"":                                             "",
	} {
		if got := Leak(text, inv); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}
