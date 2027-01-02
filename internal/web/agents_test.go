package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/agent"
	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/store"
)

var agentTokenRe = regexp.MustCompile(`cairna_[0-9a-f]{8}_[A-Za-z0-9_-]{43}`)

func sendReport(t *testing.T, h http.Handler, token, body string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://cairn.test"+agent.Path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

func TestAgents(t *testing.T) {
	s, st := demoServer(t)
	now := demoNow
	s.Now = func() time.Time { return now }
	c := &usageChannel{}
	s.Alerts = &alert.Monitor{Notifiers: []alert.Notifier{c}, Now: s.Now}
	h := handler(t, s)
	b := loginAs(t, st, h, "tech", store.RoleTech)
	node := demoInventory().Nodes[0]

	if res, _ := b.post(agentsPath, agentsPath, url.Values{"machine": {"proxmox:pve:nobody"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("unknown machine: %d", res.StatusCode)
	}
	if res, _ := b.post(agentsPath, agentsPath, url.Values{"machine": {node.Ref.String()}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d", res.StatusCode)
	}
	_, page := b.get(agentsPath)
	token := agentTokenRe.FindString(page)
	if token == "" || !strings.Contains(page, "En attente") {
		t.Fatal("no token shown")
	}
	if _, page := b.get(agentsPath); agentTokenRe.MatchString(page) {
		t.Error("token shown twice")
	}
	if res, _ := b.post(agentsPath, agentsPath, url.Values{"machine": {node.Ref.String()}}); res.StatusCode != http.StatusConflict {
		t.Errorf("second agent: %d", res.StatusCode)
	}

	// Neither kind of token is taken for the other.
	api, rec, _ := store.NewToken("x", []string{store.ScopeInfra}, "t", now, 0)
	if err := st.CreateToken(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", api, token[:len(token)-1] + "!", "cairna_00000000_" + strings.Repeat("a", 43)} {
		if code := sendReport(t, h, bad, `{}`); code != http.StatusUnauthorized {
			t.Errorf("token %q: %d", bad, code)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "http://cairn.test/api/v1/usage", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	out := httptest.NewRecorder()
	if h.ServeHTTP(out, req); out.Code != http.StatusUnauthorized {
		t.Errorf("an agent reads the API: %d", out.Code)
	}

	for body, want := range map[string]int{"{": 400, `{"host":"` + strings.Repeat("x", agent.MaxBytes) + `"}`: 400} {
		if code := sendReport(t, h, token, body); code != want {
			t.Errorf("bad body: %d", code)
		}
	}
	report := func(cpu float64) {
		t.Helper()
		v := 0.4
		raw, _ := json.Marshal(agent.Report{Version: "v0", Host: "x", OS: "<b>Debian</b>", CPU: &v, Disks: []agent.Disk{{Mount: "/", Used: 1 << 30, Total: 4 << 30}, {Mount: "/data", Used: 95 << 30, Total: 100 << 30}},
			Sensors: []agent.Sensor{{Kind: agent.SensorCPU, Name: "k10temp Tctl", Celsius: cpu}, {Kind: agent.SensorDisk, Name: "nvme0", Celsius: 44}}})
		if code := sendReport(t, h, token, string(raw)); code != http.StatusNoContent {
			t.Fatalf("report: %d", code)
		}
	}
	recorder := metrics.Recorder{Store: st, Now: s.Now, Logf: t.Logf, Meters: func() map[string]core.Meter { return map[string]core.Meter{"agents": s.AgentMeter()} }}
	round := func(cpu float64, silent bool) string {
		t.Helper()
		now = now.Add(metrics.Every)
		if !silent {
			report(cpu)
		}
		if err := recorder.Record(t.Context()); err != nil {
			t.Fatal(err)
		}
		c.got = nil
		s.AlertUsage(t.Context())
		var said []string
		for _, e := range c.got {
			mark := "!"
			if e.Resolved {
				mark = "ok "
			}
			for _, l := range e.Lines {
				said = append(said, mark+l)
			}
		}
		return strings.Join(said, " | ")
	}
	if got := round(95, false); !strings.HasPrefix(got, "!/data ("+node.Name+") : disque rempli à 95 %") {
		t.Errorf("disk: %q", got)
	}
	if got := round(95, false); got != "!"+node.Name+" : processeur à 95 °C" {
		t.Errorf("hot: %q", got)
	}

	_, page = b.get(agentsPath)
	for _, want := range []string{"Reçu", "95 °C", "44 °C", "k10temp Tctl", "&lt;b&gt;Debian", "Pas la version de la console"} {
		if !strings.Contains(page, want) {
			t.Errorf("page: missing %q", want)
		}
	}
	machine := performancePath + "/" + refURL(node.Ref)
	for path, want := range map[string]string{machine: "Températures</h2>", performancePath: "Processeur trop chaud."} {
		if _, page := b.get(path); !strings.Contains(page, want) {
			t.Errorf("%s: missing %q", path, want)
		}
	}
	if _, page := b.get(performancePath + "/" + refURL(agentDiskRef(node.Ref, "/data"))); !strings.Contains(page, "Disque presque plein.") {
		t.Error("no page for the second disk")
	}

	// Silence is told once, ends nothing, and is over at the next report.
	var told []string
	for range 5 {
		if got := round(0, true); got != "" {
			told = append(told, got)
		}
	}
	if len(told) != 1 || !strings.Contains(told[0], node.Name+" : l'agent ne répond plus depuis le ") {
		t.Errorf("silent: %q", told)
	}
	if _, page := b.get(agentsPath); !strings.Contains(page, "Ne répond plus") {
		t.Error("page: silence not shown")
	}
	if got := round(95, false); !strings.HasPrefix(got, "ok ") || !strings.Contains(got, "l'agent ne répond plus") {
		t.Errorf("back: %q", got)
	}

	s.Lang = "en"
	en := loginAs(t, st, handler(t, s), "tech")
	for _, path := range []string{agentsPath, machine, performancePath} {
		_, body := en.get(path)
		for _, line := range strings.Split(tagRe.ReplaceAllString(body, "\n"), "\n") {
			if isFrench(line) {
				t.Errorf("%s: French left: %q", path, strings.TrimSpace(line))
			}
		}
	}
	s.Lang = "fr"

	list, _ := st.Agents(t.Context())
	if res, _ := b.post(agentsPath, agentsPath+"/"+list[0].ID+"/revoquer", url.Values{}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("revoke: %d", res.StatusCode)
	}
	if code := sendReport(t, h, token, `{}`); code != http.StatusUnauthorized {
		t.Errorf("revoked: %d", code)
	}
	if got := round(0, true); strings.Contains(got, "agent") {
		t.Errorf("a revoked agent is told: %q", got)
	}
	ro := loginAs(t, st, h, "chef", store.RoleCEO)
	if _, page := ro.get(agentsPath); strings.Contains(page, "Créer son jeton") {
		t.Error("the form shows without the right")
	}
	if res, _ := ro.post("/compte", agentsPath, url.Values{"machine": {node.Ref.String()}}); res.StatusCode != http.StatusForbidden {
		t.Errorf("without the right: %d", res.StatusCode)
	}
}

// A console that just started has heard from nobody: this is not silence.
func TestAgentsAfterAStop(t *testing.T) {
	s, st := demoServer(t)
	now := demoNow
	s.Now = func() time.Time { return now }
	_, a, err := store.NewAgent(demoInventory().Nodes[0].Ref, core.UsageNode, "n", "t", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateAgent(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveReport(t.Context(), a.ID, agent.Report{}, now); err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Hour)
	for i := range 4 {
		current := map[string]string{}
		if _, ok := s.agentAlerts(t.Context(), current); !ok || len(current) != i/3 {
			t.Errorf("round %d: %v", i, current)
		}
		now = now.Add(metrics.Every)
	}
}

func TestAgentHealth(t *testing.T) {
	s, st := demoServer(t)
	now := demoNow
	s.Now = func() time.Time { return now }
	c := &usageChannel{}
	s.Alerts = &alert.Monitor{Notifiers: []alert.Notifier{c}, Now: s.Now}
	_, a, err := store.NewAgent(core.SourceRef{System: "manual", Instance: "saisie", ID: "nas"}, core.UsageNode, "nas", "t", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateAgent(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	// round gives what is said after this report, nil for none.
	round := func(r *agent.Report) string {
		t.Helper()
		now = now.Add(metrics.Every)
		if r != nil {
			if err := st.SaveReport(t.Context(), a.ID, *r, now); err != nil {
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
		return strings.Join(said, " | ")
	}
	pool := func(state string) *agent.Report {
		return &agent.Report{Pools: []agent.Pool{{Kind: agent.PoolZFS, Name: "tank", State: state}, {Kind: agent.PoolRAID, Name: "md0", State: agent.PoolOnline}}}
	}
	drive := func(failing bool, wear int) *agent.Report {
		return &agent.Report{Drives: []agent.Drive{{Name: "sda", Model: "X1", Failing: failing, Wear: &wear}}}
	}
	const degraded = "nas : ZFS tank dégradé, un disque manque ou est en panne (DEGRADED)"
	for i, step := range []struct {
		report *agent.Report
		want   string
	}{
		{pool(agent.PoolOnline), ""}, {pool(agent.PoolDegraded), degraded}, {pool(agent.PoolDegraded), ""},
		{nil, ""}, // nothing is known: neither over nor told again
		{pool(agent.PoolMoving), ""}, {pool(agent.PoolOnline), "ok " + degraded},
		{pool(agent.PoolDegraded), degraded}, {pool("SUSPENDED"), "nas : ZFS tank hors service (SUSPENDED)"},
		{&agent.Report{}, ""}, {pool(agent.PoolOnline), ""}, // removed
		{drive(false, 12), ""}, {drive(false, 90), "nas : disque sda X1 usé, à remplacer bientôt"}, {drive(false, 91), ""},
		{drive(true, 91), "nas : disque sda X1 s'annonce en panne"}, {drive(false, 0), "ok nas : disque sda X1 s'annonce en panne"},
		{&agent.Report{Drives: []agent.Drive{{Name: "sda", Model: "X1", Unreadable: 8}}}, "nas : disque sda X1 ne lit plus certains secteurs"},
		{drive(false, 0), "ok nas : disque sda X1 ne lit plus certains secteurs"},
	} {
		if got := round(step.report); got != step.want {
			t.Errorf("step %d: %q, want %q", i, got, step.want)
		}
	}
	// Cairn reads the disks of a Proxmox host by itself.
	host := store.Agent{Kind: core.UsageNode, Machine: core.SourceRef{System: "proxmox"}, Report: *drive(true, 0)}
	if x := healthOf(host); len(x) != 1 || x[0].Alert != "" || x[0].Tone != "bad" {
		t.Errorf("proxmox host: %+v", x)
	}

	r := pool(agent.PoolDegraded)
	r.Drives = drive(true, 0).Drives
	round(r)
	if _, page := loginAs(t, st, handler(t, s), "tech", store.RoleTech).get(agentsPath); !strings.Contains(page, `badge-warn">dégradé`) || !strings.Contains(page, `RAID md0 : <span class="badge badge-ok">en bon état`) || !strings.Contains(page, `Disque sda X1 : <span class="badge badge-bad">`) {
		t.Error("page: health not shown")
	}
	s.Lang = "en"
	_, body := loginAs(t, st, handler(t, s), "tech").get(agentsPath)
	if !strings.Contains(body, "degraded, a disk is missing or failing") {
		t.Error("page: not translated")
	}
	for _, line := range strings.Split(tagRe.ReplaceAllString(body, "\n"), "\n") {
		if isFrench(line) {
			t.Errorf("French left: %q", strings.TrimSpace(line))
		}
	}
}
