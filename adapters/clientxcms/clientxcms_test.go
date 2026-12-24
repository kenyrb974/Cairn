package clientxcms

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// edgeCases holds the handwritten responses: cases the real ones lack.
var edgeCases = filepath.Join("..", "..", "testdata", "clientxcms", "v1", "cas-limites")

func fakeBilling(t *testing.T, dir string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write: %s %s", r.Method, r.URL)
			http.Error(w, "read only", http.StatusMethodNotAllowed)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("Authorization = %q", got)
		}
		if r.URL.Query().Get("per_page") != "100" {
			t.Errorf("per_page = %q", r.URL.Query().Get("per_page"))
		}
		var file string
		switch r.URL.Path {
		case "/api/application/customers":
			file = "customers_page" + r.URL.Query().Get("page") + ".json"
		case "/api/application/services":
			if r.URL.Query().Get("include") != "customer" {
				t.Errorf("services include = %q", r.URL.Query().Get("include"))
			}
			file = "services_page" + r.URL.Query().Get("page") + ".json"
		}
		b, err := os.ReadFile(filepath.Join(dir, file))
		if file == "" || err != nil {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// The responses come from a real ClientXCMS (see testdata/README.md).
func TestCollectContract(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata", "clientxcms", "v1")
	p, err := New("main", fakeBilling(t, dir).URL, "test-token").Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Customers) != 1 || p.Customers[0].Name != "texte-11 texte-12" || p.Customers[0].Email != "client1@example.com" {
		t.Fatalf("customers = %+v", p.Customers)
	}
	if len(p.Services) != 2 {
		t.Fatalf("services = %d, want 2 (pagination)", len(p.Services))
	}
	a, b := p.Services[0], p.Services[1]
	if a.Ref.ID != "1" || a.Status != "active" || a.PanelType != "pterodactyl" || a.ServerHint != "1" ||
		a.CustomerEmail != "client1@example.com" || a.Product != "1" ||
		!a.DueDate.Equal(time.Date(2027, 1, 24, 3, 59, 21, 0, time.UTC)) || !a.CreatedAt.Equal(time.Date(2026, 12, 24, 3, 59, 21, 0, time.UTC)) {
		t.Errorf("service 1 = %+v", a)
	}
	if b.Ref.ID != "2" || b.Status != "suspended" || b.ServerHint != "2" || b.Product != "2" {
		t.Errorf("service 2 = %+v", b)
	}
}

func TestCollectEdgeCases(t *testing.T) {
	p, err := New("main", fakeBilling(t, edgeCases).URL, "test-token").Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Customers) != 2 || p.Customers[0].Name != "Alice Martin" || p.Customers[1].Email != "bob@example.com" {
		t.Fatalf("customers = %+v", p.Customers)
	}
	if len(p.Services) != 3 {
		t.Fatalf("services = %d, want 3 (pagination)", len(p.Services))
	}
	a, b, c := p.Services[0], p.Services[1], p.Services[2]
	if a.Ref.ID != "1234" || a.Ref.System != "clientxcms" || a.Status != "active" || a.PanelType != "pterodactyl" ||
		a.ServerHint != "5" || a.CustomerEmail != "alice@example.com" || a.Product != "3" ||
		!a.DueDate.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("service 1234 = %+v", a)
	}
	if b.ServerHint != "7" || b.Status != "suspended" || b.DueDate.IsZero() {
		t.Errorf("service 1235 = %+v (string server_id, SQL date)", b)
	}
	if c.ServerHint != "" || !c.DueDate.IsZero() || c.CustomerEmail != "bob@example.com" {
		t.Errorf("service 1236 = %+v (empty data, null customer)", c)
	}
}
