package pterodactyl

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// fakePanel serves fixtures and fails the test on anything that is not a
// read: Collect must never write.
func fakePanel(t *testing.T, dir string) (*httptest.Server, *[]string) {
	t.Helper()
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write: %s %s", r.Method, r.URL)
			http.Error(w, "read only", http.StatusMethodNotAllowed)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("Authorization header = %q", got)
		}
		if r.URL.Query().Get("per_page") != "100" {
			t.Errorf("%s: per_page = %q, want 100", r.URL.Path, r.URL.Query().Get("per_page"))
		}
		page := r.URL.Query().Get("page")
		var file string
		switch {
		case r.URL.Path == "/api/application/servers":
			if !strings.Contains(r.URL.Query().Get("include"), "allocations") || !strings.Contains(r.URL.Query().Get("include"), "user") {
				t.Errorf("servers: include = %q", r.URL.Query().Get("include"))
			}
			file = "servers_page" + page + ".json"
		case r.URL.Path == "/api/application/nodes":
			file = "nodes.json"
		case r.URL.Path == "/api/application/nodes/1/allocations":
			file = "node_1_allocations.json"
		default:
			http.NotFound(w, r)
			return
		}
		body, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func newTestAdapter(t *testing.T, system, url string) *Adapter {
	t.Helper()
	a, err := New("eu", system, url, "test-token", "")
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// The responses come from a real panel (see testdata/README.md).
func TestCollectContract(t *testing.T) {
	srv, _ := fakePanel(t, filepath.Join("..", "..", "testdata", "pterodactyl", "v1"))
	p, err := newTestAdapter(t, "pterodactyl", srv.URL).Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Servers) != 2 {
		t.Fatalf("servers = %d, want 2 (pagination)", len(p.Servers))
	}
	s := p.Servers[0]
	if s.Ref != (core.SourceRef{System: "pterodactyl", Instance: "eu", ID: "1"}) || s.NodeID != "1" ||
		s.UUID != "00000001-0000-4000-8000-000000000001" || s.ExternalID != "" || s.Suspended ||
		s.OwnerEmail != "client1@example.com" {
		t.Errorf("server 1 = %+v", s)
	}
	if len(s.IPs) != 1 || s.IPs[0].String() != "203.0.113.1" || len(s.Endpoints) != 1 {
		t.Errorf("server 1 IPs = %v, endpoints = %v", s.IPs, s.Endpoints)
	}
	if s.Size == nil || s.Size.Memory <= 0 || s.Size.Disk <= 0 || s.Size.Ports != 1 {
		t.Errorf("server 1 size = %+v", s.Size)
	}
	if o := p.Servers[1]; !o.Suspended || o.ExternalID != "2" {
		t.Errorf("server 2 = %+v", o)
	}
	if len(p.Nodes) != 1 {
		t.Fatalf("nodes = %d", len(p.Nodes))
	}
	if n := p.Nodes[0]; n.AllocationsTotal != 17 || n.AllocationsUsed != 2 || n.FQDN != "203.0.113.1" || n.TLSPort != 0 {
		t.Errorf("node = %+v", n)
	}
	want := core.Resources{MemoryTotal: 5000, MemoryLimit: 5000, MemorySold: 4096, DiskTotal: 25000, DiskLimit: 25000, DiskSold: 13312}
	if r := p.Nodes[0].Resources; r == nil || *r != want {
		t.Errorf("resources = %+v, want %+v", r, want)
	}
}

// The main allocation comes first, wherever the panel puts it.
func TestMainAddressFirst(t *testing.T) {
	var s server
	if err := json.Unmarshal([]byte(`{"id":1,"allocation":12,"relationships":{"allocations":{"data":[
		{"attributes":{"id":10,"ip":"203.0.113.10","port":25570}},
		{"attributes":{"id":11,"ip":"203.0.113.10","port":25571}},
		{"attributes":{"id":12,"ip":"203.0.113.11","port":25565}}]}}}`), &s); err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprint(newTestAdapter(t, "pterodactyl", "https://panel.example.com").toServer(s).Endpoints)
	if got != "[203.0.113.11:25565 203.0.113.10:25570 203.0.113.10:25571]" {
		t.Error(got)
	}
}

// The Pelican responses are handwritten. They also cover two ports on one
// address and overallocation, for both panels.
func TestCollectContractPelican(t *testing.T) {
	srv, _ := fakePanel(t, filepath.Join("..", "..", "testdata", "pelican", "v1"))
	p, err := newTestAdapter(t, "pelican", srv.URL).Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Servers) != 2 {
		t.Fatalf("servers = %d, want 2 (pagination)", len(p.Servers))
	}
	s := p.Servers[0]
	if s.Ref.System != "pelican" || s.Ref.Instance != "eu" || s.Ref.ID != "5" {
		t.Errorf("ref = %+v", s.Ref)
	}
	if s.ExternalID != "1234" || s.OwnerEmail != "alice@example.com" || s.Suspended || s.NodeID != "1" {
		t.Errorf("server 5 = %+v", s)
	}
	if len(s.Endpoints) != 2 {
		t.Errorf("server 5 endpoints = %v (want both ports)", s.Endpoints)
	}
	if len(s.IPs) != 1 || s.IPs[0].String() != "203.0.113.10" {
		t.Errorf("server 5 IPs = %v (want deduplicated)", s.IPs)
	}
	if o := p.Servers[1]; !o.Suspended || o.ExternalID != "" {
		t.Errorf("server 6 = %+v", o)
	}
	if len(p.Nodes) != 1 {
		t.Fatalf("nodes = %d", len(p.Nodes))
	}
	if n := p.Nodes[0]; n.AllocationsTotal != 4 || n.AllocationsUsed != 3 || n.FQDN != "node1.example.com" || n.TLSPort != 443 {
		t.Errorf("node = %+v", n)
	}
	want := core.Resources{MemoryTotal: 65536, MemoryLimit: 81920, MemorySold: 8192, DiskTotal: 512000, DiskLimit: 512000, DiskSold: 40960}
	if r := p.Nodes[0].Resources; r == nil || *r != want {
		t.Errorf("resources = %+v, want %+v", r, want)
	}
}

func TestCollectRetriesThenFails(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Error(w, "boom", http.StatusBadGateway)
	}))
	defer srv.Close()
	c := httpx.New(nil)
	c.Backoff = time.Millisecond
	_, err := newTestAdapter(t, "pterodactyl", srv.URL).WithClient(c).Collect(context.Background())
	if err == nil {
		t.Fatal("expected error")
	}
	if hits != 4 {
		t.Errorf("hits = %d, want 1 + 3 retries", hits)
	}
}

func TestCollectNoRetryOn403(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Error(w, `{"errors":[{"code":"AccessDeniedHttpException"}]}`, http.StatusForbidden)
	}))
	defer srv.Close()
	_, err := newTestAdapter(t, "pterodactyl", srv.URL).Collect(context.Background())
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "test-token") {
		t.Fatal("token leaked into error")
	}
	if hits != 1 {
		t.Errorf("hits = %d, want 1", hits)
	}
}

func TestCAFileMustContainPEM(t *testing.T) {
	f := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(f, []byte("not a cert"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := New("eu", "pterodactyl", "https://p.example.com", "t", f)
	if err == nil || !strings.Contains(err.Error(), "PEM") {
		t.Fatalf("err = %v", err)
	}
}

func TestNewRejectsUnknownSystem(t *testing.T) {
	if _, err := New("x", "wisp", "https://p.example.com", "t", ""); err == nil {
		t.Fatal("expected error")
	}
}

// Without the figures (an older panel, a trimmed answer), the node is
// "unknown", not "full" or "empty".
func TestNodeResources(t *testing.T) {
	if r := (node{Memory: 1024, Disk: 1024}).resources(0); r != nil {
		t.Errorf("no allocated_resources: %+v", r)
	}
	var n node
	if err := json.Unmarshal([]byte(`{"memory":0,"disk":1024,"allocated_resources":{"memory":1,"disk":1}}`), &n); err != nil {
		t.Fatal(err)
	}
	if r := n.resources(0); r != nil {
		t.Errorf("node without a declared memory: %+v", r)
	}
}

// Only what concerns an installation is kept from the status of a server.
func TestInstallation(t *testing.T) {
	a := newTestAdapter(t, "pterodactyl", "https://panel.example.com")
	for status, want := range map[string]string{
		`null`: "", `"installing"`: "installing", `"install_failed"`: "install_failed",
		`"reinstall_failed"`: "install_failed", `"suspended"`: "", `"restoring_backup"`: "",
	} {
		var s server
		if err := json.Unmarshal([]byte(`{"id":1,"status":`+status+`}`), &s); err != nil {
			t.Fatal(err)
		}
		if got := a.toServer(s).Installation; got != want {
			t.Errorf("%s: %q, want %q", status, got, want)
		}
	}
}
