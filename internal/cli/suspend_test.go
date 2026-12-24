package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// fakeWorld is a stateful ClientXCMS + Pterodactyl pair. Billing suspend
// does NOT propagate to the panel, to exercise the second confirmation.
type fakeWorld struct {
	mu            sync.Mutex
	serviceStatus string
	serverSusp    bool
	expiresAt     string // service due date, empty for none
	writes        []string
}

func (w *fakeWorld) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		defer w.mu.Unlock()
		if r.Method == http.MethodPost {
			w.writes = append(w.writes, r.URL.Path)
			switch r.URL.Path {
			case "/bill/api/application/services/1234/suspend":
				w.serviceStatus = "suspended"
				rw.Write([]byte(`{"data":{},"result":[]}`))
			case "/ptero/api/application/servers/5/suspend":
				w.serverSusp = true
				rw.WriteHeader(http.StatusNoContent)
			default:
				t.Errorf("unexpected write %s", r.URL.Path)
				http.Error(rw, "no", 400)
			}
			return
		}
		server := map[string]any{"id": 5, "external_id": "1234", "name": "Survie Alice", "suspended": w.serverSusp, "user": 1, "node": 1,
			"relationships": map[string]any{"user": map[string]any{"attributes": map[string]any{"email": "alice@example.com"}}}}
		service := map[string]any{"id": 1234, "customer_id": 1, "name": "Survie Alice", "type": "pterodactyl", "status": w.serviceStatus, "data": map[string]any{"server_id": 5}}
		one := func(v any) map[string]any {
			return map[string]any{"data": []any{v}, "meta": map[string]any{"current_page": 1, "last_page": 1, "total": 1, "pagination": map[string]any{"current_page": 1, "total_pages": 1}}}
		}
		if w.expiresAt != "" {
			service["expires_at"] = w.expiresAt
		}
		var body any
		switch r.URL.Path {
		case "/ptero/api/application/servers":
			body = one(map[string]any{"attributes": server})
		case "/ptero/api/application/servers/5":
			body = map[string]any{"attributes": server}
		case "/ptero/api/application/nodes":
			body = map[string]any{"data": []any{}, "meta": map[string]any{"pagination": map[string]any{"total_pages": 1}}}
		case "/bill/api/application/customers":
			body = one(map[string]any{"id": 1, "email": "alice@example.com"})
		case "/bill/api/application/services":
			body = one(service)
		default:
			http.NotFound(rw, r)
			return
		}
		json.NewEncoder(rw).Encode(body)
	})
}

func worldConfig(t *testing.T, url string) string {
	base := strings.Replace(url, "127.0.0.1", "localhost", 1)
	cfg := filepath.Join(t.TempDir(), "cairn.json")
	os.WriteFile(cfg, []byte(fmt.Sprintf(`{"sources":[
		{"name":"eu","type":"pterodactyl","url":"%s/ptero","token_env":"T"},
		{"name":"main","type":"clientxcms","url":"%s/bill","token_env":"T"}],
		"store":{"type":"mongo","uri_env":"M","database":"cairn"}}`, base, base)), 0o600)
	return cfg
}

func TestSuspendEndToEnd(t *testing.T) {
	w := &fakeWorld{serviceStatus: "active"}
	srv := httptest.NewServer(w.handler(t))
	defer srv.Close()
	cfg := worldConfig(t, srv.URL)
	mem := memory.New()
	env := func(in string, out *bytes.Buffer) Env {
		return Env{
			In: strings.NewReader(in), Out: out, Err: out,
			Getenv:    func(k string) string { return map[string]string{"T": "t", "M": "mongodb://unused"}[k] },
			OpenStore: func(context.Context, *config.Config) (store.Store, error) { return mem, nil },
		}
	}

	var out bytes.Buffer
	err := Run([]string{"suspend", "-config", cfg, "-service", "clientxcms:main:1234", "-actor", "keny", "-settle", "0"}, env("1234\n5\n", &out))
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if len(w.writes) != 2 || !w.serverSusp || w.serviceStatus != "suspended" {
		t.Fatalf("writes = %v\n%s", w.writes, out.String())
	}
	ev, _ := mem.ListAudit(context.Background(), store.AuditFilter{})
	if len(ev) != 4 {
		t.Fatalf("audit events = %d", len(ev))
	}

	out.Reset()
	if err := Run([]string{"audit", "-config", cfg}, env("", &out)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "pterodactyl:eu:5") || !strings.Contains(out.String(), "keny") {
		t.Errorf("audit output:\n%s", out.String())
	}
}

func TestSuspendWrongConfirmation(t *testing.T) {
	w := &fakeWorld{serviceStatus: "active"}
	srv := httptest.NewServer(w.handler(t))
	defer srv.Close()
	var out bytes.Buffer
	err := Run([]string{"suspend", "-config", worldConfig(t, srv.URL), "-service", "clientxcms:main:1234", "-actor", "keny"}, Env{
		In: strings.NewReader("oops\n"), Out: &out, Err: &out,
		Getenv:    func(k string) string { return "x" },
		OpenStore: func(context.Context, *config.Config) (store.Store, error) { return memory.New(), nil },
	})
	if err == nil || len(w.writes) != 0 {
		t.Fatalf("err = %v, writes = %v", err, w.writes)
	}
}
