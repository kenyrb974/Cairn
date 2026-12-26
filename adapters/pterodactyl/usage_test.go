package pterodactyl

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// usagePanel serves n servers, two per node, and counts what is asked.
type usagePanel struct {
	mu     sync.Mutex
	asked  []string
	answer func(uuid string) (int, string)
}

func (p *usagePanel) take() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.asked
	p.asked = nil
	slices.Sort(out)
	return out
}

func newUsagePanel(t *testing.T, servers []string) (*usagePanel, *Adapter) {
	t.Helper()
	p := &usagePanel{}
	mux := http.NewServeMux()
	page := func(items []string) string {
		return `{"data":[` + strings.Join(items, ",") + `],"meta":{"pagination":{"total_pages":1}}}`
	}
	mux.HandleFunc("GET /api/application/servers", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, page(servers)) })
	mux.HandleFunc("GET /api/application/nodes", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, page([]string{`{"attributes":{"id":1,"name":"eu-1"}}`, `{"attributes":{"id":2,"name":"eu-2"}}`}))
	})
	mux.HandleFunc("GET /api/client/servers/{uuid}/resources", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ptlc_x" {
			t.Error("wrong key")
		}
		p.mu.Lock()
		p.asked = append(p.asked, r.PathValue("uuid"))
		p.mu.Unlock()
		code, body := p.answer(r.PathValue("uuid"))
		w.WriteHeader(code)
		fmt.Fprint(w, body)
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	a, err := New("eu", "pterodactyl", ts.URL, "ptla_x", "")
	if err != nil {
		t.Fatal(err)
	}
	a.pace = time.Microsecond
	return p, a
}

func usageServer(id, node int, limits, more string) string {
	return fmt.Sprintf(`{"attributes":{"id":%d,"uuid":"u%03d","name":"s%d","node":%d,"limits":%s%s}}`, id, id, id, node, limits, more)
}

func TestUsage(t *testing.T) {
	running, err := os.ReadFile("../../testdata/pterodactyl/v1/client/cas-limites/resources.json")
	if err != nil {
		t.Fatal(err)
	}
	const limits = `{"memory":1024,"disk":4096,"cpu":151}`
	p, a := newUsagePanel(t, []string{
		usageServer(1, 1, limits, `,"relationships":[]`), // as Pterodactyl 2 answers
		usageServer(2, 1, `{"memory":0,"disk":0,"cpu":0}`, ""),
		usageServer(3, 2, limits, ""),
		usageServer(4, 2, limits, `,"suspended":true`),
		usageServer(5, 2, limits, `,"status":"installing"`),
		usageServer(6, 2, limits, ""),
	})
	p.answer = func(uuid string) (int, string) {
		switch uuid {
		case "u003":
			return 200, strings.Replace(string(running), "running", "offline", 1)
		case "u006":
			return 404, "{}"
		}
		return 200, string(running)
	}
	ctx := context.Background()
	if list, err := a.Usage(ctx); err != nil || list != nil || len(p.take()) != 0 {
		t.Errorf("without a client key: %v %v", list, err)
	}
	if err := a.AllowPower("ptlc_x", ""); err != nil {
		t.Fatal(err)
	}
	list, err := a.Usage(ctx)
	if err != nil || len(list) != 3 {
		t.Fatalf("%+v %v", list, err)
	}
	if got := strings.Join(p.take(), " "); got != "u001 u002 u003 u006" {
		t.Errorf("asked %s", got)
	}
	by := map[string]core.Usage{}
	for _, u := range list {
		by[u.Ref.ID] = u
	}
	u := by["1"]
	if u.Kind != core.UsageServer || u.Name != "s1" || u.Host != "eu-1" || u.At.IsZero() || u.CPU == nil || *u.CPU != 0.5 ||
		u.MemUsed != 768<<20 || u.MemTotal != 1<<30 || u.DiskUsed != 1<<30 || u.DiskTotal != 4<<30 || *u.NetInTotal != 120000 || *u.NetOutTotal != 450000 {
		b, _ := json.Marshal(u)
		t.Errorf("running: %s", b)
	}
	if u := by["2"]; u.CPU != nil || u.MemTotal != 0 || u.DiskTotal != 0 || u.NetInTotal == nil {
		t.Errorf("without limits: %+v", u)
	}
	if u := by["3"]; u.CPU != nil || u.MemTotal != 0 || u.NetInTotal != nil || u.DiskTotal != 4<<30 {
		t.Errorf("off: %+v", u)
	}
}

func TestUsageTakesTurns(t *testing.T) {
	var servers []string
	const n = usageRound + 20
	for i := range n {
		servers = append(servers, usageServer(i+1, 1, `{"memory":1,"disk":1,"cpu":1}`, ""))
	}
	p, a := newUsagePanel(t, servers)
	p.answer = func(string) (int, string) { return 200, `{"attributes":{"current_state":"running"}}` }
	a.AllowPower("ptlc_x", "")
	seen := map[string]bool{}
	for range 2 {
		if _, err := a.Usage(context.Background()); err != nil {
			t.Fatal(err)
		}
		asked := p.take()
		if len(asked) != usageRound {
			t.Errorf("%d requests", len(asked))
		}
		for _, u := range asked {
			seen[u] = true
		}
	}
	if len(seen) != n {
		t.Errorf("%d servers measured in two rounds, want %d", len(seen), n)
	}
}

func TestUsageFailures(t *testing.T) {
	var servers []string
	for i := range 40 {
		servers = append(servers, usageServer(i+1, 1+i%2, `{"memory":1,"disk":1,"cpu":1}`, ""))
	}
	p, a := newUsagePanel(t, servers)
	a.AllowPower("ptlc_x", "")
	a.pace = 5 * time.Millisecond
	odd := func(uuid string) bool { return strings.ContainsAny(uuid[3:], "13579") } // node 1

	p.answer = func(uuid string) (int, string) {
		if odd(uuid) {
			return 404, "{}"
		}
		return 200, `{"attributes":{"current_state":"running"}}`
	}
	list, err := a.Usage(context.Background())
	if err != nil || len(list) != 20 {
		t.Errorf("a node down: %d servers, %v", len(list), err)
	}
	if n := len(p.take()); n < 20+usageFailures || n > 20+usageFailures+4 {
		t.Errorf("a node down: %d requests", n)
	}

	p.answer = func(string) (int, string) { return 403, "{}" }
	if list, err := a.Usage(context.Background()); err == nil || list != nil {
		t.Errorf("wrong key: %v, %v", list, err)
	}
	if n := len(p.take()); n > 5 {
		t.Errorf("wrong key: %d requests", n)
	}
}
