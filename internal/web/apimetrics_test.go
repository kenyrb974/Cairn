package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/store"
)

func TestMetricText(t *testing.T) {
	var m metricText
	m.add("a", "First.", 0.5, "name", "x\"y\\z\n\xff", "host", "")
	m.add("a", "First.", 2)
	m.add("b", "Second.", 1e9)
	want := "# HELP a First.\n# TYPE a gauge\na{name=\"x\\\"y\\\\z\\n\",host=\"\"} 0.5\na 2\n# HELP b Second.\n# TYPE b gauge\nb 1e+09\n"
	if m.sb.String() != want {
		t.Errorf("%s", m.sb.String())
	}
}

func TestAPIMetrics(t *testing.T) {
	s, st := demoServer(t)
	cpu, disk, full := 42.5, 90.0, 99.0
	at := s.Now().Add(-time.Minute)
	if err := st.SaveUsage(t.Context(), []metrics.Sample{
		{Ref: ref("proxmox", "pve", "pve1"), Kind: core.UsageNode, Name: "pve1", At: at, CPU: &cpu, Checked: true},
		{Ref: ref("proxmox", "pve", "local"), Kind: core.UsageStorage, Name: "local", Host: "pve1", At: at, Disk: &disk},
		{Ref: ref("pterodactyl", "eu", "7"), Kind: core.UsageServer, Name: "smp", At: at, Disk: &full},
		{Ref: ref("proxmox", "pve", "old"), Kind: core.UsageNode, Name: "old", At: at.Add(-2 * time.Hour), CPU: &cpu},
	}); err != nil {
		t.Fatal(err)
	}
	without := func(where, body string, texts ...string) {
		for _, x := range texts {
			if strings.Contains(body, x) {
				t.Errorf("%s: %q is there", where, x)
			}
		}
	}
	h := handler(t, s)
	get := func(tok, q string) (int, string) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/metrics"+q, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if ct := rec.Header().Get("Content-Type"); rec.Code == 200 && ct != "text/plain; version=0.0.4; charset=utf-8" {
			t.Error(ct)
		}
		return rec.Code, rec.Body.String()
	}
	if code, _ := get("", ""); code != http.StatusUnauthorized {
		t.Errorf("without a token: %d", code)
	}
	_, all := get(newToken(t, st, store.ScopeInfra), "")
	line := regexp.MustCompile(`^(?:# (?:HELP|TYPE) cairn_\w+ .+|cairn_\w+(?:\{(?:[a-z]+="(?:[^"\\]|\\.)*",?)+\})? -?[0-9.e+-]+)$`)
	seen := map[string]bool{}
	for l := range strings.Lines(all) {
		l = strings.TrimSuffix(l, "\n")
		if !line.MatchString(l) {
			t.Errorf("not a metric: %q", l)
		}
		if seen[l] {
			t.Errorf("twice: %q", l)
		}
		seen[l] = true
	}
	hasTexts(t, "metrics", all, `cairn_health{part="database"} 0`, `cairn_findings{severity="high"} 5`, `cairn_servers_suspended{source=`, `status="active"} 4`,
		`cairn_source_up{source="main",system="clientxcms"} 1`, `cairn_backup_targets{state="stale"} 3`,
		`cairn_machine_cpu_ratio{ref="proxmox:pve:pve1",name="pve1",kind="node",host=""} 0.425`, `cairn_machine_disk_ratio{ref="proxmox:pve:local",name="local",kind="storage",host="pve1"} 0.9`,
		`cairn_machine_faults{ref="proxmox:pve:pve1",name="pve1",kind="node",host=""} 0`)
	without("metrics", all, `kind="server",host`, `name="old"`)
	if _, body := get(newToken(t, st, store.ScopeInfra), "?servers=1"); !strings.Contains(body, `cairn_machine_disk_ratio{ref="pterodactyl:eu:7"`) {
		t.Error("the servers were asked for")
	}
	// Another right sees no machine, and no name.
	_, body := get(newToken(t, st, store.PermStatus), "?servers=1")
	hasTexts(t, "without infra", body, "cairn_findings", "cairn_services")
	without("without infra", body, "cairn_machine_", "cairn_backup_", "pve1")
}

// The ready-made dashboard and alerts must not wait for a figure that Cairn
// does not write, or no longer does.
func TestPrometheusFilesUseKnownMetrics(t *testing.T) {
	code, err := os.ReadFile("apimetrics.go")
	if err != nil {
		t.Fatal(err)
	}
	name := regexp.MustCompile(`\bcairn_[a-z_]+`)
	known := map[string]bool{}
	for _, x := range name.FindAllString(string(code), -1) {
		known[x] = true
	}
	for _, file := range []string{"grafana-cairn.json", "cairn.rules.yml"} {
		b, err := os.ReadFile("../../deploy/prometheus/" + file)
		if err != nil {
			t.Fatal(err)
		}
		used := name.FindAllString(string(b), -1)
		if len(used) < 5 {
			t.Errorf("%s: %d metrics", file, len(used))
		}
		for _, x := range used {
			if !known[x] {
				t.Errorf("%s: no metric %s", file, x)
			}
		}
		if strings.HasSuffix(file, ".json") && !json.Valid(b) {
			t.Errorf("%s: not JSON", file)
		}
	}
}
