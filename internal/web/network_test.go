package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/cflink"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
)

// linkedOperator adds the accounts linked in the console to the fake sources.
type linkedOperator struct {
	fakeOperator
	l *cflink.Linker
}

func (o linkedOperator) Collect(ctx context.Context) *core.Inventory {
	inv := o.fakeOperator.Collect(ctx)
	add := core.Collect(ctx, o.l.Collectors(ctx), nil, func() time.Time { return demoNow })
	inv.Sources = append(inv.Sources, add.Sources...)
	inv.Zones = append(inv.Zones, add.Zones...)
	inv.IPs = append(inv.IPs, add.IPs...)
	inv.Records = append(inv.Records, add.Records...)
	inv.Tunnels = append(inv.Tunnels, add.Tunnels...)
	inv.Errors = append(inv.Errors, add.Errors...)
	inv.Warnings = append(inv.Warnings, add.Warnings...)
	return inv
}

// fakeCloudflare lets the console link accounts on a local fake API. The
// token "refused" is rejected, "no-tunnel" cannot read the tunnels, any
// other one works.
func fakeCloudflare(t testing.TB, s *Server, f *fakeSources) *cflink.Linker {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("write to Cloudflare: %s %s", r.Method, r.URL)
		}
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		tunnel := strings.Contains(r.URL.Path, "/cfd_tunnel")
		if token == "refused" || token == "no-tunnel" && tunnel {
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"Authentication error"}]}`))
			return
		}
		result := "[]"
		switch {
		case r.URL.Path == "/zones":
			result = `[{"id":"z9","name":"example.org","status":"active","account":{"id":"a9","name":"Boutique"}}]`
		case r.URL.Query().Get("type") == "CNAME":
			result = `[{"id":"r9","type":"CNAME","name":"boutique.example.org","content":"t9.cfargotunnel.com","proxied":true}]`
		case strings.HasSuffix(r.URL.Path, "/configurations"):
			result = `{"source":"cloudflare","config":{"ingress":[{"hostname":"boutique.example.org","service":"http://localhost:3000"},{"service":"http_status:404"}]}}`
		case tunnel:
			result = `[{"id":"t9","name":"boutique","status":"healthy","config_src":"cloudflare"}]`
		}
		w.Write([]byte(`{"success":true,"errors":[],"result":` + result + `}`))
	}))
	t.Cleanup(srv.Close)
	s.Cloudflare = &cflink.Linker{Store: s.Store.(store.NetworkStore), Box: &secret.Box{Path: filepath.Join(t.TempDir(), "cairn.key")},
		Reserved: []string{"main", "eu", "pve", "cf"}, BaseURL: srv.URL}
	s.Operator = linkedOperator{fakeOperator{f}, s.Cloudflare}
	return s.Cloudflare
}

func networkServer(t *testing.T) (*Server, store.NetworkStore, *browser) {
	s, st, f, _ := liveServer(t)
	fakeCloudflare(t, s, f)
	b := &browser{t: t, h: handler(t, s)}
	b.login("ops", testPassword) // infra and network, not billing
	return s, st, b
}

func TestLinkCloudflareAccount(t *testing.T) {
	const page = "/reseau/cloudflare"
	_, st, b := networkServer(t)
	ctx := context.Background()

	for token, want := range map[string]string{"refused": "Cloudflare refuse ce jeton", "": "Colle le jeton", "é b": "Cloudflare refuse ce jeton"} {
		res, body := b.post(page, page, url.Values{"name": {"boutique"}, "token": {token}})
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, want) {
			t.Errorf("token %q: %d, want %q", token, res.StatusCode, want)
		}
	}
	for _, name := range []string{"cf", "Deux mots", ""} {
		if res, _ := b.post(page, page, url.Values{"name": {name}, "token": {"tok-secret-1234"}}); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("name %q: %d", name, res.StatusCode)
		}
	}
	if list, _ := st.CloudflareAccounts(ctx); len(list) != 0 {
		t.Fatalf("refused accounts were kept: %+v", list)
	}

	if res, body := b.post(page, page, url.Values{"name": {"boutique"}, "token": {"tok-secret-1234"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("link: %d %s", res.StatusCode, body)
	}
	_, body := b.get(page)
	for _, want := range []string{"Compte Cloudflare lié.", "example.org", "Boutique"} {
		if !strings.Contains(body, want) {
			t.Errorf("accounts page: missing %q", want)
		}
	}
	// The subdomain shows at once, with its tunnel.
	if _, net := b.get("/reseau?q=boutique"); !strings.Contains(net, "boutique.example.org") || !strings.Contains(net, "http://localhost:3000") {
		t.Error("the linked zone is not on the network page")
	}

	// The token is nowhere in clear.
	list, _ := st.CloudflareAccounts(ctx)
	if len(list) != 1 || strings.Contains(list[0].SealedToken, "secret") {
		t.Fatalf("stored = %+v", list)
	}
	if raw, _ := json.Marshal(list); strings.Contains(string(raw), "v1:") {
		t.Error("the sealed token must not be serialised")
	}
	events, _ := st.(store.Store).ListAudit(ctx, store.AuditFilter{Target: "cloudflare:boutique"})
	if len(events) != 2 {
		t.Errorf("audit = %+v", events)
	}
	for _, e := range events {
		if strings.Contains(e.Detail, "secret") {
			t.Errorf("token in the audit log: %+v", e)
		}
	}
	if strings.Contains(body, "tok-secret") {
		t.Error("token on the page")
	}

	if res, body := b.post(page, page, url.Values{"name": {"boutique"}, "token": {"tok"}}); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "déjà lié sous ce nom") {
		t.Errorf("duplicate: %d", res.StatusCode)
	}
	b.post(page, page+"/boutique/retirer", url.Values{})
	if list, _ := st.CloudflareAccounts(ctx); len(list) != 0 {
		t.Error("account not removed")
	}
	if _, net := b.get("/reseau"); strings.Contains(net, "example.org") {
		t.Error("removed zone still shown")
	}
}

func TestLinkCloudflareWithoutTunnelRight(t *testing.T) {
	const page = "/reseau/cloudflare"
	_, _, b := networkServer(t)
	b.post(page, page, url.Values{"name": {"boutique"}, "token": {"no-tunnel"}})
	if _, body := b.get(page); !strings.Contains(body, "Lu en partie") || !strings.Contains(body, "Cloudflare Tunnel Read") {
		t.Error("the missing right is not explained")
	}
	if _, body := b.get("/reseau"); !strings.Contains(body, "tunnels non lus") || !strings.Contains(body, "boutique.example.org") {
		t.Error("the zone must show, with a warning")
	}
}

func TestNetworkRights(t *testing.T) {
	s, st, _ := networkServer(t)
	compta := &browser{t: t, h: handler(t, s)}
	compta.login("compta", testPassword)
	if res, _ := compta.get("/reseau/cloudflare"); res.StatusCode != http.StatusForbidden {
		t.Errorf("billing reads the accounts: %d", res.StatusCode)
	}
	if res, _ := compta.post("/compte", "/reseau/cloudflare", url.Values{"name": {"x"}, "token": {"tok"}}); res.StatusCode != http.StatusForbidden {
		t.Errorf("billing links an account: %d", res.StatusCode)
	}
	if list, _ := st.CloudflareAccounts(context.Background()); len(list) != 0 {
		t.Error("account linked without the right")
	}
}

func TestHostnames(t *testing.T) {
	_, st, b := networkServer(t)
	_, body := b.get("/reseau")
	for _, want := range []string{"map.example.net", "Alice Martin", "Tunnel inconnu", "Tunnel hors ligne", "Aucun DNS", "atelier"} {
		if !strings.Contains(body, want) {
			t.Errorf("network page: missing %q", want)
		}
	}
	if strings.Contains(body, "/facturation/services/") {
		t.Error("links to billing pages shown without the billing role")
	}
	if _, only := b.get("/reseau?tunnel=" + url.QueryEscape("cloudflare:cf:t2")); !strings.Contains(only, "david-rust.example.net") || strings.Contains(only, "map.example.net") {
		t.Error("tunnel filter")
	}
	if res, _ := b.get("/reseau/domaines/nope.example.net"); res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown hostname: %d", res.StatusCode)
	}

	// panel.example.net leads to localhost: only an operator can tell.
	page := "/reseau/domaines/panel.example.net"
	if res, _ := b.post(page, page, url.Values{"service": {"clientxcms:main:999"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("unknown service: %d", res.StatusCode)
	}
	b.post(page, page, url.Values{"service": {"clientxcms:main:104"}})
	if _, body := b.get(page); !strings.Contains(body, "David Petit") || !strings.Contains(body, "Choisi à la main") {
		t.Error("hostname not linked by hand")
	}
	b.post(page, page, url.Values{"service": {""}})
	if links, _ := st.HostLinks(context.Background()); len(links) != 0 {
		t.Errorf("links = %+v", links)
	}

	// The customer, service and server pages list their subdomains.
	admin := &browser{t: t, h: b.h}
	admin.login("keny", testPassword)
	for _, p := range []string{"/facturation/clients/clientxcms:main:1", "/facturation/services/clientxcms:main:101", "/infra/serveurs/pterodactyl:eu:11"} {
		if _, body := admin.get(p); !strings.Contains(body, "map.example.net") {
			t.Errorf("%s: subdomain missing", p)
		}
	}
}
