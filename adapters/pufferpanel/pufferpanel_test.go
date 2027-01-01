package pufferpanel

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("../../testdata/pufferpanel/v3.0/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// panel answers as PufferPanel 3.0.9 did, unless change says otherwise.
func panel(t *testing.T, change func(w http.ResponseWriter, r *http.Request) bool) *Adapter {
	t.Helper()
	perPage = 2
	t.Cleanup(func() { perPage = 100 })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if change != nil && change(w, r) {
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/oauth2/token" {
			if r.PostFormValue("grant_type") != "client_credentials" || r.PostFormValue("client_id") != "id" || r.PostFormValue("client_secret") != "secret" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write(fixture(t, "bad_client.json"))
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"tok","token_type":"Bearer","expires_in":3600,"scope":"login admin"}`))
			return
		}
		if r.Method != http.MethodGet {
			t.Errorf("%s %s", r.Method, r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		file := map[string]string{
			"/api/nodes":                  "nodes.json",
			"/api/servers?limit=2&page=1": "servers_1.json",
			"/api/servers?limit=2&page=2": "servers_2.json",
			"/api/servers/srvalice/user":  "people_one.json",
			"/api/servers/srvdeux/user":   "people_two.json",
			"/api/servers/srvseul/user":   "people_none.json",
			"/api/servers/srvbruno/user":  "people_none.json",
		}[r.URL.RequestURI()]
		if file == "" {
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(fixture(t, file))
	}))
	t.Cleanup(srv.Close)
	a, err := New("jeux", srv.URL+"/", "id", "secret", "")
	if err != nil {
		t.Fatal(err)
	}
	c := httpx.New(nil)
	c.MaxRetries, c.Backoff = 1, time.Millisecond
	return a.WithClient(c)
}

func TestCollect(t *testing.T) {
	p, err := panel(t, nil).Collect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Nodes) != 2 || len(p.Servers) != 4 {
		t.Fatalf("%d nodes, %d servers", len(p.Nodes), len(p.Servers))
	}
	byID := map[string]core.Server{}
	for _, s := range p.Servers {
		byID[s.Ref.ID] = s
	}
	alice := byID["srvalice"]
	if alice.Ref.String() != "pufferpanel:jeux:srvalice" || alice.Name != "Minecraft Alice" || alice.OwnerEmail != "alice@example.net" || alice.NodeID != "0" ||
		len(alice.Endpoints) != 1 || alice.Endpoints[0] != netip.MustParseAddrPort("203.0.113.10:25565") || len(alice.IPs) != 1 {
		t.Errorf("%+v", alice)
	}
	// Two people have access: neither is said to own it. 0.0.0.0 is no address.
	if two := byID["srvdeux"]; two.OwnerEmail != "" || two.IPs != nil || two.Endpoints != nil {
		t.Errorf("%+v", two)
	}
	// The list gives every node the id 0: the name tells them apart.
	if got := byID["srvbruno"].NodeID; got != "1" {
		t.Errorf("node of srvbruno: %q", got)
	}
	for _, n := range p.Nodes {
		if want := map[string]string{"node-fr": "node1.example.com", "LocalNode": ""}[n.Name]; n.FQDN != want {
			t.Errorf("%+v", n)
		}
	}
}

// The panel always lists itself as a node, even when it runs no server.
func TestUnusedLocalNode(t *testing.T) {
	a := panel(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api/servers" {
			_, _ = w.Write([]byte(`{"servers":[],"paging":{"page":1,"pageSize":2,"maxSize":100,"total":0}}`))
			return true
		}
		return false
	})
	p, err := a.Collect(t.Context())
	if err != nil || len(p.Nodes) != 1 || p.Nodes[0].Name != "node-fr" || len(p.Servers) != 0 {
		t.Errorf("%+v, %v", p, err)
	}
}

func TestServerDeletedMeanwhile(t *testing.T) {
	a := panel(t, func(w http.ResponseWriter, r *http.Request) bool {
		gone := r.URL.Path == "/api/servers/srvalice/user"
		if gone {
			w.WriteHeader(http.StatusNotFound)
		}
		return gone
	})
	if p, err := a.Collect(t.Context()); err != nil || len(p.Servers) != 4 {
		t.Errorf("%+v, %v", p, err)
	}
}

func TestErrors(t *testing.T) {
	answer := func(path string, code int, body string) func(http.ResponseWriter, *http.Request) bool {
		return func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path != path {
				return false
			}
			w.WriteHeader(code)
			_, _ = w.Write([]byte(body))
			return true
		}
	}
	status := func(code int) func(error) bool {
		return func(err error) bool {
			var se *httpx.StatusError
			return errors.As(err, &se) && se.Code == code
		}
	}
	any := func(err error) bool { return err != nil }
	for name, c := range map[string]struct {
		change func(http.ResponseWriter, *http.Request) bool
		want   func(error) bool
	}{
		"wrong secret":    {answer("/oauth2/token", 400, `{"error":"invalid_client"}`), status(401)},
		"login forbidden": {answer("/oauth2/token", 403, ``), status(403)},
		"a customer":      {answer("/oauth2/token", 200, `{"access_token":"tok","scope":"login self.clients"}`), func(err error) bool { return errors.Is(err, ErrAdmin) }},
		"not the panel":   {answer("/oauth2/token", 200, `{}`), any},
		"nodes refused":   {answer("/api/nodes", 403, ``), status(403)},
		"nodes no list":   {answer("/api/nodes", 200, `null`), func(err error) bool { return errors.Is(err, httpx.ErrNoList) }},
		"node without id": {answer("/api/nodes", 200, `[{"name":"x"}]`), any},
		"servers down":    {answer("/api/servers", 500, ``), status(500)},
		"servers no list": {answer("/api/servers", 200, `{}`), func(err error) bool { return errors.Is(err, httpx.ErrNoList) }},
		"bad JSON":        {answer("/api/servers", 200, `<html>`), any},
		"people down":     {answer("/api/servers/srvdeux/user", 502, ``), status(502)},
	} {
		p, err := panel(t, c.change).Collect(context.Background())
		if p != nil || !c.want(err) {
			t.Errorf("%s: %+v, %v", name, p, err)
		}
		if err != nil && (strings.Contains(err.Error(), "secret=") || strings.Contains(err.Error(), "tok ")) {
			t.Errorf("%s: a secret in %v", name, err)
		}
	}
	tries := 0
	a := panel(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api/nodes" {
			if tries++; tries == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				return true
			}
		}
		return false
	})
	if _, err := a.Collect(t.Context()); err != nil || tries != 2 {
		t.Errorf("429 then a list: %d tries, %v", tries, err)
	}
}
