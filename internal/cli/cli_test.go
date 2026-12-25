package cli

import (
	"bytes"
	"github.com/kenyrb974/cairn/internal/distribution"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStatsEndToEnd(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata", "pterodactyl", "v1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("write attempted: %s", r.Method)
		}
		file := map[string]string{
			"/api/application/servers":             "servers_page" + r.URL.Query().Get("page") + ".json",
			"/api/application/nodes":               "nodes.json",
			"/api/application/nodes/1/allocations": "node_1_allocations.json",
		}[r.URL.Path]
		b, err := os.ReadFile(filepath.Join(dir, file))
		if file == "" || err != nil {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	defer srv.Close()

	cfg := filepath.Join(t.TempDir(), "cairn.json")
	body := `{"sources":[{"name":"eu","type":"pterodactyl","url":"` + strings.Replace(srv.URL, "127.0.0.1", "localhost", 1) + `","token_env":"CAIRN_TEST_TOKEN"}]}`
	os.WriteFile(cfg, []byte(body), 0o600)

	var out bytes.Buffer
	err := Run([]string{"stats", "-config", cfg}, Env{Out: &out, Err: &out, Getenv: func(k string) string {
		if k == "CAIRN_TEST_TOKEN" {
			return "t"
		}
		return ""
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"pterodactyl (eu)", "serveurs 2 (suspendus 1)", "nœuds 1", "allocations 2 / 17"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output missing %q:\n%s", want, out.String())
		}
	}
}

func TestUnknownCommandAndHelp(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Main([]string{"nope"}, nil, &out, &errOut, func(string) string { return "" }); code != 1 {
		t.Errorf("unknown command exit = %d", code)
	}
	out.Reset()
	if code := Main([]string{"help"}, nil, &out, &errOut, func(string) string { return "" }); code != 0 {
		t.Errorf("help exit = %d", code)
	}
	for _, want := range []string{"inventory", "stats", "version"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("usage missing %q", want)
		}
	}
	if code := Main([]string{"stats", "-h"}, nil, &out, &errOut, func(string) string { return "" }); code != 0 {
		t.Errorf("stats -h exit = %d", code)
	}
}

// driftOutput runs "cairn drift" on a panel and a billing system that serve
// the given folders.
func driftOutput(t *testing.T, panelDir, billDir string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("write attempted: %s", r.Method)
		}
		pg := r.URL.Query().Get("page")
		file := map[string]string{
			"/ptero/api/application/servers":             filepath.Join(panelDir, "servers_page"+pg+".json"),
			"/ptero/api/application/nodes":               filepath.Join(panelDir, "nodes.json"),
			"/ptero/api/application/nodes/1/allocations": filepath.Join(panelDir, "node_1_allocations.json"),
			"/bill/api/application/customers":            filepath.Join(billDir, "customers_page"+pg+".json"),
			"/bill/api/application/services":             filepath.Join(billDir, "services_page"+pg+".json"),
		}[r.URL.Path]
		b, err := os.ReadFile(file)
		if file == "" || err != nil {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	defer srv.Close()
	base := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)
	cfg := filepath.Join(t.TempDir(), "cairn.json")
	os.WriteFile(cfg, []byte(`{"sources":[
		{"name":"eu","type":"pterodactyl","url":"`+base+`/ptero","token_env":"T"},
		{"name":"main","type":"clientxcms","url":"`+base+`/bill","token_env":"T"}]}`), 0o600)

	var out, errOut bytes.Buffer
	code := Main([]string{"drift", "-config", cfg}, nil, &out, &errOut, everyVar("t"))
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s\n%s", code, errOut.String(), out.String())
	}
	return out.String()
}

// everyVar sets every variable, except the one that names a folder.
func everyVar(v string) func(string) string {
	return func(name string) string {
		if name == distribution.Env {
			return ""
		}
		return v
	}
}

// Real responses of a panel and a billing system that agree: each service
// is linked to its server, one active and one suspended.
func TestDriftEndToEnd(t *testing.T) {
	out := driftOutput(t, filepath.Join("..", "..", "testdata", "pterodactyl", "v1"), filepath.Join("..", "..", "testdata", "clientxcms", "v1"))
	if !strings.Contains(out, "Aucun écart détecté") {
		t.Errorf("unexpected finding:\n%s", out)
	}
}

// Handwritten responses, with an orphan server. The Pelican files stand in
// for the panel: both panels answer in the same form.
func TestDriftOrphanEndToEnd(t *testing.T) {
	out := driftOutput(t, filepath.Join("..", "..", "testdata", "pelican", "v1"), filepath.Join("..", "..", "testdata", "clientxcms", "v1", "cas-limites"))
	// Fixtures: service 1234 active <-> server 5 running (ok), server 6 orphan
	// and suspended (D03), service 1235 suspended with hint 7 that does not
	// exist (no link, not active: nothing), service 1236 pending, type none.
	if !strings.Contains(out, "D03") || !strings.Contains(out, "pterodactyl:eu:6") {
		t.Errorf("expected D03 for server 6:\n%s", out)
	}
	if strings.Contains(out, "D01") || strings.Contains(out, "D02") {
		t.Errorf("unexpected high finding:\n%s", out)
	}
}
