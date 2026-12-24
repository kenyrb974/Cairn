package web

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

func TestParseTarget(t *testing.T) {
	for in, want := range map[string]struct {
		prefix, host string
		port         uint16
	}{
		"203.0.113.10":                 {"203.0.113.10/32", "", 0},
		" 203.0.113.10:25565 ":         {"203.0.113.10/32", "", 25565},
		"http://203.0.113.10:8080/x?y": {"203.0.113.10/32", "", 8080},
		"::ffff:203.0.113.10":          {"203.0.113.10/32", "", 0},
		"2001:db8::1":                  {"2001:db8::1/128", "", 0},
		"[2001:db8::1]:80":             {"2001:db8::1/128", "", 80},
		"203.0.113.77/24":              {"203.0.113.0/24", "", 0},
		"https://Play.Example.net/a":   {"", "play.example.net", 0},
		"play.example.net:25565":       {"", "play.example.net", 25565},
		"alice":                        {"", "alice", 0},
	} {
		got := parseTarget(in)
		p := ""
		if got.Prefix.IsValid() {
			p = got.Prefix.String()
		}
		if p != want.prefix || got.Host != want.host || got.Port != want.port {
			t.Errorf("parseTarget(%q) = %+v, want %+v", in, got, want)
		}
	}
}

// sharedInventory puts bob-creative on alice's address, with its own port.
func sharedInventory() *core.Inventory {
	inv := demoInventory()
	inv.Servers[4].IPs, inv.Servers[4].Endpoints = ips("203.0.113.10"), endpoints("203.0.113.10:25570")
	return inv
}

func names(hs []holder) string {
	var out []string
	for _, h := range hs {
		n := "-"
		if h.Server != nil {
			n = h.Server.Name
		}
		c := "-"
		if h.Customer != nil {
			c = h.Customer.Name
		}
		out = append(out, n+"/"+c)
	}
	return strings.Join(out, " ")
}

func TestSearchAddress(t *testing.T) {
	inv := sharedInventory()
	// A VPS known to billing only.
	inv.Services = append(inv.Services, core.Service{Ref: ref("clientxcms", "main", "200"), CustomerEmail: "david@example.net", Name: "vps", Status: core.StatusActive, IPs: ips("198.51.100.50")})
	ix := newIndex(inv)
	for q, want := range map[string]string{
		"203.0.113.10":           "survie-alice/Alice Martin bob-creative/Bob Leroy",
		"203.0.113.10:8123":      "survie-alice/Alice Martin",
		"203.0.113.10:25570":     "bob-creative/Bob Leroy",
		"play.example.net:25570": "bob-creative/Bob Leroy",
		"198.51.100.50":          "-/David Petit",
		"198.51.100.0/24":        "-/David Petit",
		"192.0.2.1":              "",
	} {
		d := ix.search(q, true, true, true)
		if !d.IsAddr || names(d.Holders) != want {
			t.Errorf("%s: holders = %q (address %v), want %q", q, names(d.Holders), d.IsAddr, want)
		}
	}
	if d := ix.search("203.0.113.10", true, true, true); !d.Shared || len(d.DNS) != 1 {
		t.Errorf("shared = %v, dns = %d", d.Shared, len(d.DNS))
	}
	if d := ix.search("203.0.113.10:1", true, true, true); !d.PortMissed || len(d.Holders) != 2 {
		t.Errorf("unknown port: missed = %v, holders = %d", d.PortMissed, len(d.Holders))
	}
	// Inventories saved before ports were collected still answer.
	inv.Servers[0].Endpoints = nil
	if hs, _ := newIndex(inv).holders(netip.MustParsePrefix("203.0.113.10/32"), 0); len(hs) != 2 {
		t.Errorf("without ports: %d holders", len(hs))
	}
}

func TestSearchText(t *testing.T) {
	ix := newIndex(demoInventory())
	d := ix.search("alice", true, true, true)
	if len(d.Customers) != 1 || len(d.Services) != 2 || len(d.Servers) != 1 {
		t.Errorf("alice: %d customers, %d services, %d servers", len(d.Customers), len(d.Services), len(d.Servers))
	}
	if d := ix.search("1a7ce997", true, true, true); len(d.Servers) != 1 {
		t.Error("the short panel id should find the server")
	}
	inv := demoInventory()
	for i := range 25 {
		inv.Customers = append(inv.Customers, core.Customer{Ref: ref("clientxcms", "main", "9"+itoa3(i)), Name: "Zed", Email: "zed@example.net"})
	}
	if d := newIndex(inv).search("zed", true, true, true); len(d.Customers) != searchLimit || d.More["customers"] != "/facturation/clients?q=zed" {
		t.Errorf("long list: %d rows, more = %q", len(d.Customers), d.More["customers"])
	}
}

// Each group of results needs the role of its space.
func TestSearchFollowsRoles(t *testing.T) {
	ix := newIndex(demoInventory())
	if d := ix.search("alice", false, true, false); len(d.Customers)+len(d.Services)+len(d.DNS) != 0 || len(d.Servers) != 1 {
		t.Error("infra must only see servers")
	}
	if d := ix.search("203.0.113.10", false, false, true); d.IsAddr || len(d.Holders) != 0 || len(d.DNS) != 1 {
		t.Error("network must only see DNS records")
	}
	if d := ix.search("play.example.net", false, false, true); len(d.Holders) != 0 {
		t.Error("network must not learn the customer behind a domain")
	}

	s, st := demoServer(t)
	u, err := store.NewUser("reseau", "un-mot-de-passe-long", []string{store.RoleNetwork}, "test", demoNow)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateUser(t.Context(), u); err != nil {
		t.Fatal(err)
	}
	h := handler(t, s)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/recherche?q="+url.QueryEscape("alice"), nil))
	if rec.Code == http.StatusOK {
		t.Error("with accounts, the search page needs a login")
	}
}

func TestSearchEscapes(t *testing.T) {
	s, _ := demoServer(t)
	_, body := get(t, handler(t, s), "/recherche?q="+url.QueryEscape(`"><script>alert(1)</script>`))
	if strings.Contains(body, "<script") {
		t.Error("query not escaped")
	}
}

// The page in French and in English, and on an empty store.
func TestSearchPageRenders(t *testing.T) {
	s, _ := demoServer(t)
	h := handler(t, s)
	for path, want := range map[string][]string{
		"/recherche?q=203.0.113.10": {"À qui est cette adresse ?", "survie-alice", "Alice Martin"},
		"/recherche?q=alice":        {"alice@example.net", "survie-alice", "alice.example.net"},
		"/anomalies":                {`href="/recherche"`},
	} {
		res, body := get(t, h, path)
		if res.StatusCode != http.StatusOK || strings.Contains(body, "<script") {
			t.Errorf("%s: status %d", path, res.StatusCode)
		}
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("%s: missing %q", path, w)
			}
		}
	}

	s, st := demoServer(t)
	if err := st.SaveInventory(t.Context(), sharedInventory()); err != nil {
		t.Fatal(err)
	}
	s.Lang = "en"
	h = handler(t, s)
	for path, want := range map[string]string{
		"/recherche":                  "One field to find",
		"/recherche?q=203.0.113.10":   "Several servers share",
		"/recherche?q=203.0.113.10:1": "No server has this port",
		"/recherche?q=192.0.2.1":      "No server or service",
		"/recherche?q=zzz":            "No results.",
	} {
		_, body := get(t, h, path)
		if !strings.Contains(body, want) {
			t.Errorf("%s: missing %q", path, want)
		}
		for _, line := range strings.Split(tagRe.ReplaceAllString(body, "\n"), "\n") {
			if isFrench(line) {
				t.Errorf("%s: French left: %q", path, strings.TrimSpace(line))
			}
		}
	}

	if res, _ := get(t, handler(t, &Server{Store: memory.New(), Version: "test"}), "/recherche?q=x"); res.StatusCode != http.StatusOK {
		t.Errorf("empty store: %d", res.StatusCode)
	}
}

func TestSearchBoxInHeader(t *testing.T) {
	s, st := demoServer(t)
	addUser(t, st, "infra", store.RoleInfra)
	b := &browser{t: t, h: handler(t, s)}
	b.login("infra", testPassword)
	if _, body := b.get("/anomalies"); !strings.Contains(body, `action="/recherche"`) {
		t.Error("no search box in the header")
	}
}
