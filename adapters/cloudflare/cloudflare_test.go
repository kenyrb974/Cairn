package cloudflare

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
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
		case strings.HasSuffix(r.URL.Path, "8415/configurations"):
			file = "tunnel_config.json"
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
	if len(p.Records) != 2 || p.Records[0].Target != "f70ff985-a4ef-4643-bbbc-4a0ed4fc8415.cfargotunnel.com" ||
		p.Records[1].Port != 25566 || p.Records[1].Target != "play.example.com" {
		t.Errorf("records = %+v", p.Records)
	}
	if len(p.Tunnels) != 2 || p.Tunnels[0].Status != "healthy" {
		t.Fatalf("tunnels = %+v", p.Tunnels)
	}
	if u := p.Tunnels[0]; !u.RoutesRead || len(u.Routes) != 1 || u.Routes[0].Hostname != "map.example.com" || u.Routes[0].Service != "http://10.0.0.5:8123" {
		t.Errorf("routes = %+v (the catch-all rule must be left out)", u)
	}
	// Locally managed: its routes are not at Cloudflare, which is no warning.
	if u := p.Tunnels[1]; !u.Local || u.RoutesRead || len(p.Warnings) != 0 {
		t.Errorf("local tunnel = %+v, warnings = %v", u, p.Warnings)
	}
}

// Without an account id, the owner of the zones is used.
func TestAccountFoundFromZones(t *testing.T) {
	p, err := New("cf", fakeCF(t).URL, "tok", "").Collect(context.Background())
	if err != nil || len(p.Tunnels) != 2 {
		t.Fatalf("p = %+v, err = %v", p, err)
	}
}

// The list of the tunnels tells how many there are, never how many pages.
func TestManyTunnels(t *testing.T) {
	const many = 205
	pages := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/accounts/acc1/cfd_tunnel":
			pages++
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			size, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
			var list []string
			for i := (page - 1) * size; i < min(page*size, many); i++ {
				list = append(list, fmt.Sprintf(`{"id":"t%d","name":"t%d","status":"healthy","config_src":"local"}`, i, i))
			}
			fmt.Fprintf(w, `{"success":true,"result":[%s],"result_info":{"count":%d,"page":%d,"per_page":%d,"total_count":%d}}`, strings.Join(list, ","), len(list), page, size, many)
		case r.URL.Path == "/zones":
			w.Write([]byte(`{"success":true,"result":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	p, err := New("cf", srv.URL, "tok", "acc1").Collect(t.Context())
	if err != nil || len(p.Tunnels) != many || pages != 3 {
		t.Errorf("%d tunnels in %d pages, %v", len(p.Tunnels), pages, err)
	}
}

func TestTunnelsRefused(t *testing.T) {
	inner := fakeCF(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "cfd_tunnel") {
			http.Error(w, `{"success":false}`, http.StatusForbidden)
			return
		}
		inner.Config.Handler.ServeHTTP(w, r)
	}))
	defer srv.Close()
	ctx := context.Background()
	p, err := New("cf", srv.URL, "tok", "").Collect(ctx)
	if err != nil || len(p.Zones) != 1 || len(p.Warnings) != 1 {
		t.Fatalf("the zones must still be read: %+v, %v", p, err)
	}
	if _, err := New("cf", srv.URL, "tok", "acc1").Collect(ctx); err == nil {
		t.Error("an account asked for in cairn.json must be read or fail")
	}
	if a, err := New("cf", srv.URL, "tok", "").Check(ctx); err != nil || a.Tunnels || len(a.Zones) != 1 {
		t.Errorf("check = %+v, %v", a, err)
	}
	if a, err := New("cf", inner.URL, "tok", "").Check(ctx); err != nil || !a.Tunnels || len(a.Accounts) != 1 {
		t.Errorf("check = %+v, %v", a, err)
	}
}

func TestCheckRefusals(t *testing.T) {
	for want, h := range map[error]http.HandlerFunc{
		ErrToken:  func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusBadRequest) },
		ErrNoZone: func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"success":true,"result":[]}`)) },
		ErrDNS: func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/zones" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.Write([]byte(`{"success":true,"result":[{"id":"z","name":"example.com"}]}`))
		},
	} {
		srv := httptest.NewServer(h)
		if _, err := New("cf", srv.URL, "tok", "").Check(context.Background()); !errors.Is(err, want) {
			t.Errorf("err = %v, want %v", err, want)
		}
		srv.Close()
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

// A token that may read no zone gets an empty list, without an error.
func TestNoZoneIsTold(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"success":true,"result":[]}`)) }))
	defer srv.Close()
	if p, err := New("cf", srv.URL, "tok", "").Collect(t.Context()); err != nil || len(p.Warnings) != 1 {
		t.Errorf("%+v %v", p, err)
	}
}
