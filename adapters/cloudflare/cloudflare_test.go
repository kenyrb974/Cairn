package cloudflare

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeCF(t *testing.T) *httptest.Server {
	dir := filepath.Join("..", "..", "testdata", "cloudflare", "v4")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write %s %s", r.Method, r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("auth = %q", r.Header.Get("Authorization"))
		}
		q := r.URL.Query()
		var file string
		switch {
		case r.URL.Path == "/zones":
			file = "zones.json"
		case strings.HasSuffix(r.URL.Path, "/dns_records"):
			file = "records_" + q.Get("type") + "_page" + q.Get("page") + ".json"
		case r.URL.Path == "/accounts/acc1/cfd_tunnel":
			if q.Get("is_deleted") != "false" {
				t.Errorf("tunnels must exclude deleted ones")
			}
			file = "tunnels.json"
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

func TestCollectContract(t *testing.T) {
	p, err := New("cf", fakeCF(t).URL, "tok", "acc1").Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Zones) != 1 || p.Zones[0].Name != "example.com" {
		t.Fatalf("zones = %+v", p.Zones)
	}
	if len(p.IPs) != 4 {
		t.Fatalf("records = %d, want 4 (A paginated + AAAA)", len(p.IPs))
	}
	if r := p.IPs[2]; r.Label != "www.example.com" || !r.Proxied || r.Zone != "example.com" {
		t.Errorf("record = %+v", r)
	}
	if len(p.Tunnels) != 2 || p.Tunnels[0].Status != "healthy" {
		t.Errorf("tunnels = %+v", p.Tunnels)
	}
}

func TestNoAccountSkipsTunnels(t *testing.T) {
	p, err := New("cf", fakeCF(t).URL, "tok", "").Collect(context.Background())
	if err != nil || len(p.Tunnels) != 0 {
		t.Fatalf("p = %+v, err = %v", p, err)
	}
}

func TestAPIErrorEnvelope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"Authentication error"}],"result":null}`))
	}))
	defer srv.Close()
	_, err := New("cf", srv.URL, "tok", "").Collect(context.Background())
	if err == nil || !strings.Contains(err.Error(), "Authentication error") {
		t.Fatalf("err = %v", err)
	}
}
