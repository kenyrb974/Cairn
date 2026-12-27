package web

import (
	"context"
	"math"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/agent"
	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// demoUsage invents 40 days of measures: one an hour, then every five
// minutes for the last 8 days, with a gap of three hours yesterday.
func demoUsage(t testing.TB, st *memory.Store, now time.Time) {
	t.Helper()
	now = now.UTC().Truncate(metrics.Every)
	const gib = 1 << 30
	machines := []struct {
		id, kind, name, host string
		cpu, mem, disk       float64
		memTotal, diskTotal  int64
		net                  float64
	}{
		{"pve1", core.UsageNode, "pve1", "", 46, 71, 38, 128 * gib, 96 * gib, 9e6},
		{"100", core.UsageVM, "eu1", "pve1", 58, 82, -1, 64 * gib, 0, 6e6},
		{"101", core.UsageVM, "eu2", "pve1", 21, 44, -1, 128 * gib, 0, 2e6},
		{"200", core.UsageContainer, "backup", "pve1", 4, 30, 64, 4 * gib, 500 * gib, 3e5},
		{"storage/pve1/local-zfs", core.UsageStorage, "local-zfs", "pve1", -1, -1, 91, 0, 3600 * gib, -1},
		{"pterodactyl:11", core.UsageServer, "mc-survie", "eu1", 62, 93, 48, 8 * gib, 20 * gib, 2e5},
		{"snmp:192.168.10.5", core.UsageDevice, "onduleur-baie", "", -1, -1, -1, 0, 0, -1},
		{"pterodactyl:12", core.UsageServer, "rust-pvp", "eu1", 34, 70, 71, 12 * gib, 40 * gib, 4e5},
	}
	var list []metrics.Sample
	add := func(at time.Time) {
		if ago := now.Sub(at); ago > 20*time.Hour && ago < 23*time.Hour {
			return
		}
		day := math.Sin((float64(at.Hour()) + float64(at.Minute())/60 - 14) / 24 * 2 * math.Pi) // busiest in the evening
		noise := math.Sin(float64(at.Unix()/300)*1.7) + math.Sin(float64(at.Unix()/300)*0.61)
		v := func(base, swing float64) *float64 {
			if base < 0 {
				return nil
			}
			x := min(max(base*(1+swing*day+0.06*noise), 0), 100)
			return &x
		}
		for _, m := range machines {
			machine := ref("proxmox", "pve", m.id)
			if id, ok := strings.CutPrefix(m.id, "pterodactyl:"); ok {
				machine = ref("pterodactyl", "eu", id)
			}
			if id, ok := strings.CutPrefix(m.id, "snmp:"); ok {
				machine = ref("snmp", "baie", id)
			}
			x := metrics.Sample{Ref: machine, Kind: m.kind, Name: m.name, Host: m.host, At: at,
				CPU: v(m.cpu, 0.45), Memory: v(m.mem, 0.08), Disk: v(m.disk, 0)}
			if x.Disk != nil {
				*x.Disk = m.disk - now.Sub(at).Hours()/24*0.4
				x.DiskTotal, x.DiskUsed = m.diskTotal, int64(*x.Disk/100*float64(m.diskTotal))
			}
			if m.id == "pve1" || m.kind == core.UsageDevice {
				watts := math.Round(210 + 80*day + 4*noise)
				if m.kind == core.UsageDevice {
					watts += 95
				}
				x.Power, x.Checked = &watts, true
			}
			if m.id == "pve1" {
				x.Faults = []core.Fault{{Kind: core.FaultFan, Part: "Fan 3"}}
			}
			if m.id == "pve1" { // customers keep coming
				*x.Memory -= now.Sub(at).Hours() / 24 * 0.3
			}
			if x.Memory != nil {
				x.MemoryTotal, x.MemoryUsed = m.memTotal, int64(*x.Memory/100*float64(m.memTotal))
			}
			if m.net >= 0 {
				in, out := m.net*(1+0.6*day+0.1*noise)/4, m.net*(1+0.6*day+0.1*noise)
				x.NetIn, x.NetOut = &in, &out
			}
			list = append(list, x)
		}
	}
	for at := now.Add(-40 * 24 * time.Hour); at.Before(now.Add(-metrics.KeepRecent)); at = at.Add(time.Hour) {
		add(at)
	}
	for at := now.Add(-metrics.KeepRecent); !at.After(now); at = at.Add(metrics.Every) {
		add(at)
	}
	if err := st.SaveUsage(context.Background(), list); err != nil {
		t.Fatal(err)
	}
}

// demoAgents gives a machine without Proxmox VE an agent, with a disk to
// replace and a RAID that lost one.
func demoAgents(t testing.TB, st *memory.Store, now time.Time) {
	t.Helper()
	_, a, err := store.NewAgent(core.SourceRef{System: "manual", Instance: "saisie", ID: "nas"}, core.UsageNode, "nas-sauvegardes", "demo", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateAgent(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	wear := 12
	r := agent.Report{Version: "v0.2.0", Host: "nas", OS: "Debian GNU/Linux 13 (trixie)", Uptime: 86400 * 40,
		Sensors: []agent.Sensor{{Kind: agent.SensorCPU, Name: "coretemp", Celsius: 51}, {Kind: agent.SensorDisk, Name: "sda", Celsius: 38}},
		Pools:   []agent.Pool{{Kind: agent.PoolZFS, Name: "tank", State: agent.PoolOnline}, {Kind: agent.PoolRAID, Name: "md0", State: agent.PoolDegraded}},
		Drives:  []agent.Drive{{Name: "sda", Model: "Exemple HDD 8 To", Failing: true}, {Name: "nvme0", Model: "Exemple SSD 1 To", Wear: &wear}}}
	if err := st.SaveReport(context.Background(), a.ID, r, now); err != nil {
		t.Fatal(err)
	}
}

// Only what was measured counts, and the present slice is not over.
func TestEnergy(t *testing.T) {
	now := demoNow
	at := func(h float64, w float64) metrics.Point {
		return metrics.Point{At: now.Add(-time.Duration(h * float64(time.Hour))), Power: &metrics.Value{Avg: w, Max: 2 * w}}
	}
	if got := energy([]metrics.Point{at(10, 500), {At: now.Add(-9 * time.Hour)}, at(1, 1000), at(0.5, 400)}, time.Hour, now); math.Abs(got-1.7) > 1e-9 {
		t.Errorf("%v kWh", got)
	}
}

// A hardware fault is told once, and ends when the device says so: its
// silence says nothing.
func TestFaultAlerts(t *testing.T) {
	s, st := demoServer(t)
	now := demoNow
	s.Now = func() time.Time { return now }
	c := &usageChannel{}
	s.Alerts = &alert.Monitor{Notifiers: []alert.Notifier{c}, Now: s.Now}
	x := metrics.Sample{Ref: ref("redfish", "baie", "192.0.2.5"), Kind: core.UsageNode, Name: "web1", Checked: true}
	psu, disk := core.Fault{Kind: core.FaultPower, Part: "PSU 1"}, core.Fault{Kind: core.FaultDisk}
	for i, step := range []struct {
		faults []core.Fault
		silent bool
		want   string
	}{
		{nil, false, ""}, {[]core.Fault{psu}, false, "web1 : alimentation en panne (PSU 1)"}, {[]core.Fault{psu}, false, ""},
		{nil, true, ""}, {nil, true, ""}, {nil, true, ""}, {nil, true, ""},
		{[]core.Fault{psu, disk}, false, "web1 : disque en panne"}, {[]core.Fault{disk}, false, "ok web1 : alimentation en panne (PSU 1)"},
		{nil, false, "ok web1 : disque en panne"},
	} {
		now = now.Add(metrics.Every)
		if !step.silent {
			x.At, x.Faults = now, step.faults
			if err := st.SaveUsage(t.Context(), []metrics.Sample{x}); err != nil {
				t.Fatal(err)
			}
		}
		c.got = nil
		s.AlertUsage(t.Context())
		var said []string
		for _, e := range c.got {
			for _, l := range e.Lines {
				if e.Resolved {
					l = "ok " + l
				}
				said = append(said, l)
			}
		}
		if got := strings.Join(said, " | "); got != step.want {
			t.Errorf("step %d: %q, want %q", i, got, step.want)
		}
	}
}

func TestPerformancePages(t *testing.T) {
	s, st := demoServer(t)
	demoUsage(t, st, demoNow)
	old := metrics.Sample{Ref: ref("proxmox", "pve", "300"), Kind: core.UsageVM, Name: "<b>stopped</b>", At: demoNow.Add(-2 * time.Hour), CPU: new(float64)}
	if err := st.SaveUsage(context.Background(), []metrics.Sample{old}); err != nil {
		t.Fatal(err)
	}
	machine := func(id string) string { return performancePath + "/" + url.PathEscape("proxmox:pve:"+id) }
	h := handler(t, s)
	for path, want := range map[string][]string{
		performancePath: {"Hôtes", "Stockages", "local-zfs", "91 %", "Presque pleins", "Plus de mesure", "À surveiller", "Disque presque plein.", "Disque plein vers le", "&lt;b&gt;stopped", "3,2 To / 3,5 To",
			"Pannes matérielles", "Ventilateur en panne</span> Fan 3", "Onduleurs, prises et switchs", "onduleur-baie", "l&#39;hôte qui la donne"},
		machine("pve1"):                   {"Processeur", "Mémoire et disque", "Réseau", "line-peak", "Mo/s", ">12:00<", "Consommation électrique", " kWh sur les heures mesurées", "Ventilateur en panne : Fan 3"},
		machine("pve1") + "?periode=7j":   {"30 jours", "<polyline"},
		machine("pve1") + "?periode=30j":  {"<polyline"},
		machine("pve1") + "?periode=1an":  {"Aucune mesure avant le", "<polyline"},
		machine("pve1") + "?periode=x":    {"<polyline"},
		machine("storage/pve1/local-zfs"): {"Mémoire et disque", "local-zfs", "Disque presque plein."},
		machine("300") + "?periode=24h":   {"Plus de mesure depuis le", "<circle"},
	} {
		res, body := get(t, h, path)
		if res.StatusCode != http.StatusOK || strings.Contains(body, "NaN") || strings.Contains(body, "Inf") {
			t.Errorf("%s: status %d", path, res.StatusCode)
		}
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("%s: missing %q", path, w)
			}
		}
	}
	// The gap of yesterday cuts each line in two.
	_, body := get(t, h, machine("pve1"))
	if n := strings.Count(body, `class="line line-peak"`); n != 4 { // processor and electricity
		t.Errorf("%d pieces of line, want 4", n)
	}
	server := url.PathEscape("pterodactyl:eu:11")
	for path, want := range map[string]string{performancePath: "Serveurs des clients</h2>", performancePath + "/" + server: "Voir la fiche du serveur", "/infra/serveurs/" + server: performancePath + "/"} {
		if _, body := get(t, h, path); !strings.Contains(body, want) {
			t.Errorf("%s: missing %q", path, want)
		}
	}
	if _, body := get(t, h, "/infra/serveurs/"+url.PathEscape("pterodactyl:eu:9")); strings.Contains(body, performancePath+"/") {
		t.Error("a server without measures links to them")
	}
	if _, body := get(t, h, machine("storage/pve1/local-zfs")); strings.Contains(body, "Réseau</h2>") {
		t.Error("a storage has no network")
	}
	if res, _ := get(t, h, machine("nobody")); res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown machine: %d", res.StatusCode)
	}

	s.Lang = "en"
	h = handler(t, s)
	for _, path := range []string{performancePath, machine("pve1"), machine("pve1") + "?periode=1an", machine("300"), performancePath + "/" + server} {
		_, body := get(t, h, path)
		for _, line := range strings.Split(tagRe.ReplaceAllString(body, "\n"), "\n") {
			if isFrench(line) || strings.Contains(line, "Mo/s") {
				t.Errorf("%s: French left: %q", path, strings.TrimSpace(line))
			}
		}
	}
}

func TestLineChartBounds(t *testing.T) {
	s := &Server{Loc: time.UTC}
	p := usagePeriods[0]
	start := usageStart(demoNow, p)
	hi := 3.0e9
	pts := []metrics.Point{{At: start, NetIn: &metrics.Value{Avg: hi, Max: hi}}, {At: start.Add(p.Length - p.Slice), NetIn: &metrics.Value{}}}
	c := s.drawLines(pts, []lineSeries{{Name: "x", Class: "a", value: func(p metrics.Point) *float64 { return &p.NetIn.Avg }}}, start, p, inBytes)
	if len(c.Dots) != 2 || len(c.Lines) != 0 || len(c.Slots) != 2 {
		t.Fatalf("%+v", c)
	}
	if c.Dots[0].Y < c.Top || c.Dots[1].Y != c.Bottom || c.Dots[0].X < c.Left || c.Dots[1].X > c.W {
		t.Errorf("outside the plot: %+v", c.Dots)
	}
	if n := len(c.Ticks); n < 3 || n > 6 {
		t.Errorf("%d ticks", n)
	}
}

func TestAPIUsage(t *testing.T) {
	s, st := demoServer(t)
	demoUsage(t, st, demoNow)
	h := handler(t, s)
	tok := newToken(t, st, store.ScopeInfra)
	code, body := apiGet(t, h, tok, "/api/v1/usage?kind=node")
	if code != http.StatusOK || len(data(body)) != 1 {
		t.Fatalf("%d %v", code, body)
	}
	if n := data(body)[0].(map[string]any); n["name"] != "pve1" || n["cpu_pct"] == nil || n["stale"] != false {
		t.Errorf("%v", n)
	}
	_, body = apiGet(t, h, tok, "/api/v1/usage?kind=storage")
	if x := data(body)[0].(map[string]any)["warnings"].([]any); len(x) != 2 || x[0].(map[string]any)["what"] != "disk" || x[1].(map[string]any)["full_at"] == nil {
		t.Errorf("warnings: %v", x)
	}
	path := "/api/v1/usage/" + url.PathEscape("proxmox:pve:pve1")
	code, body = apiGet(t, h, tok, path+"?period=30d")
	if points, _ := body["points"].([]any); code != http.StatusOK || body["slice_seconds"] != 4.0*3600 || len(points) < 170 {
		t.Errorf("%d %v %d points", code, body["slice_seconds"], len(points))
	}
	if code, _ := apiGet(t, h, tok, path+"?period=2h"); code != http.StatusBadRequest {
		t.Errorf("bad period: %d", code)
	}
	if code, _ := apiGet(t, h, tok, "/api/v1/usage/x"); code != http.StatusNotFound {
		t.Errorf("unknown: %d", code)
	}
	if code, _ := apiGet(t, h, newToken(t, st, store.PermCustomers), path); code != http.StatusForbidden {
		t.Errorf("without the right: %d", code)
	}
}

type usageChannel struct{ got []alert.Event }

func (c *usageChannel) Name() string            { return "test" }
func (c *usageChannel) Wants(k alert.Kind) bool { return k == alert.KindCapacity }
func (c *usageChannel) Send(_ context.Context, e alert.Event) error {
	c.got = append(c.got, e)
	return nil
}

func TestAlertUsage(t *testing.T) {
	s, st := demoServer(t)
	now := demoNow
	s.Now = func() time.Time { return now }
	c := &usageChannel{}
	s.Alerts = &alert.Monitor{Notifiers: []alert.Notifier{c}, Now: s.Now}
	round := func(disk float64, silent bool) []alert.Event {
		t.Helper()
		now = now.Add(metrics.Every)
		if !silent {
			x := metrics.Sample{Ref: ref("proxmox", "pve", "s"), Kind: core.UsageStorage, Name: "zfs", Host: "pve1", At: now, Disk: &disk}
			if err := st.SaveUsage(t.Context(), []metrics.Sample{x}); err != nil {
				t.Fatal(err)
			}
		}
		c.got = nil
		s.AlertUsage(t.Context())
		return c.got
	}
	if e := round(80, false); len(e) != 0 {
		t.Errorf("fine: %v", e)
	}
	if e := round(93, false); len(e) != 1 || e[0].Resolved || e[0].Lines[0] != "zfs (pve1) : disque rempli à 93 %" {
		t.Errorf("full: %v", e)
	}
	if e := round(88, false); len(e) != 0 {
		t.Errorf("hovering: %v", e)
	}
	// Silence is not good news.
	for range 6 {
		if e := round(0, true); len(e) != 0 {
			t.Errorf("silent: %v", e)
		}
	}
	// An inventory without anomaly says nothing of the machines either.
	s.Alerts.Inventory(t.Context(), &core.Inventory{})
	if len(c.got) != 0 {
		t.Errorf("inventory: %v", c.got)
	}
	if e := round(50, false); len(e) != 1 || !e[0].Resolved {
		t.Errorf("emptied: %v", e)
	}
	if e := round(95, false); len(e) != 1 {
		t.Errorf("full again: %v", e)
	}
	// A customer who uses all they bought is not an outage.
	full := 99.0
	now = now.Add(metrics.Every)
	if err := st.SaveUsage(t.Context(), []metrics.Sample{{Ref: ref("pterodactyl", "eu", "1"), Kind: core.UsageServer, At: now, Disk: &full}}); err != nil {
		t.Fatal(err)
	}
	c.got = nil
	if s.AlertUsage(t.Context()); len(c.got) != 0 {
		t.Errorf("panel server: %v", c.got)
	}
	now = now.Add(metrics.KeepRecent + time.Hour)
	if e := round(0, true); len(e) != 0 {
		t.Errorf("removed: %v", e)
	}
}
