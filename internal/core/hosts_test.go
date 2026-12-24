package core

import (
	"net/netip"
	"slices"
	"strconv"
	"testing"
)

func hostsFixture() *Inventory {
	cf := func(id string) SourceRef { return SourceRef{"cloudflare", "cf", id} }
	pt := func(id string) SourceRef { return SourceRef{"pterodactyl", "eu", id} }
	cx := func(id string) SourceRef { return SourceRef{"clientxcms", "main", id} }
	ip := netip.MustParseAddr
	eps := func(s ...string) (out []netip.AddrPort) {
		for _, v := range s {
			out = append(out, netip.MustParseAddrPort(v))
		}
		return
	}
	a := func(id, name, addr string) IPRecord {
		return IPRecord{Ref: cf(id), Addr: ip(addr), Label: name, Zone: "example.com"}
	}
	cname := func(id, name, target string) DNSRecord {
		return DNSRecord{Ref: cf(id), Type: "CNAME", Name: name, Target: target, Zone: "example.com", Proxied: true}
	}
	return &Inventory{
		Zones: []Zone{{Ref: cf("z"), Name: "example.com"}},
		Nodes: []Node{{Ref: pt("1"), FQDN: "Node1.example.com"}},
		Servers: []Server{
			{Ref: pt("11"), NodeID: "1", IPs: []netip.Addr{ip("203.0.113.1")}, Endpoints: eps("203.0.113.1:25565")},
			{Ref: pt("12"), NodeID: "1", IPs: []netip.Addr{ip("203.0.113.1")}, Endpoints: eps("203.0.113.1:25566")},
			{Ref: pt("13"), NodeID: "1", IPs: []netip.Addr{ip("10.0.0.1")}, Endpoints: eps("10.0.0.1:30000")},
			{Ref: pt("14"), NodeID: "2", IPs: []netip.Addr{ip("203.0.113.40")}, Endpoints: eps("203.0.113.40:25565")},
		},
		Services: []Service{
			{Ref: cx("101"), Name: "alice", Status: StatusActive},
			{Ref: cx("102"), Name: "bob", Status: StatusCancelled},
			{Ref: cx("103"), Name: "shop.example.org", Status: StatusActive},
			{Ref: cx("104"), Name: "survival", Status: StatusActive},
		},
		Links: []Link{{Service: cx("101"), Server: pt("11"), Method: LinkExternalID}, {Service: cx("102"), Server: pt("12"), Method: LinkExternalID}, {Service: cx("104"), Server: pt("14"), Method: LinkProbable}},
		IPs:   []IPRecord{a("a1", "node1.example.com", "203.0.113.1"), a("a2", "shared.example.com", "203.0.113.1"), a("a3", "solo.example.com", "203.0.113.40"), a("a4", "alice.example.com", "192.0.2.9")},
		Records: []DNSRecord{
			{Ref: cf("s1"), Type: "SRV", Name: "_minecraft._tcp.play.example.com", Target: "node1.example.com", Port: 25566, Zone: "example.com"},
			{Ref: cf("s2"), Type: "SRV", Name: "_minecraft._tcp.private.example.com", Target: "node1.example.com", Port: 30000, Zone: "example.com"},
			cname("c1", "map.example.com", "T1.cfargotunnel.com"),
			cname("c2", "alias.example.com", "map.example.com."),
			cname("c3", "lost.example.com", "gone.cfargotunnel.com"),
			cname("c4", "bare.example.com", "t1.cfargotunnel.com"),
			cname("c5", "any.wild.example.com", "t2.cfargotunnel.com"),
			cname("c6", "k1._domainkey.example.com", "dkim.mail.example"),
			cname("c7", "www.shop.example.org", "pages.example"),
			cname("c8", "loop.example.com", "loop.example.com"),
		},
		Tunnels: []Tunnel{
			{Ref: cf("t1"), Status: "healthy", RoutesRead: true, Routes: []TunnelRoute{{Hostname: "map.example.com", Service: "http://203.0.113.1:25565"}, {Hostname: "nodns.example.com", Service: "http://localhost:1"}}},
			{Ref: cf("t2"), Status: "down", RoutesRead: true, Routes: []TunnelRoute{{Hostname: "*.wild.example.com", Service: "http://localhost:2"}}},
		},
	}
}

func TestResolveHosts(t *testing.T) {
	got := map[string]Host{}
	for _, h := range ResolveHosts(hostsFixture(), map[string]string{"lost.example.com": "clientxcms:main:101", "bare.example.com": "clientxcms:main:gone"}) {
		got[h.Name] = h
	}
	id := func(r *SourceRef) string {
		if r == nil {
			return ""
		}
		return r.ID
	}
	for name, want := range map[string]struct {
		via, tunnel, service, method string
		probable                     bool
		candidates                   int
		problems                     []string
	}{
		"node1.example.com":    {via: ViaDirect},
		"shared.example.com":   {via: ViaDirect, candidates: 2},
		"solo.example.com":     {via: ViaDirect, service: "104", method: HostAddress, probable: true}, // the server's own link is only probable
		"alice.example.com":    {via: ViaDirect, service: "101", method: HostLabel, probable: true},
		"play.example.com":     {via: ViaDirect, service: "102", method: HostEndpoint, problems: []string{HostStopped}},
		"private.example.com":  {via: ViaDirect, method: HostEndpoint}, // by node and port
		"map.example.com":      {via: ViaTunnel, tunnel: "t1", service: "101", method: HostEndpoint},
		"alias.example.com":    {via: ViaTunnel, tunnel: "t1", problems: []string{HostNoRoute}},
		"lost.example.com":     {via: ViaTunnel, service: "101", method: HostManual, problems: []string{HostTunnelUnknown}},
		"bare.example.com":     {via: ViaTunnel, tunnel: "t1", problems: []string{HostNoRoute}},
		"any.wild.example.com": {via: ViaTunnel, tunnel: "t2", problems: []string{HostTunnelDown}},
		"*.wild.example.com":   {via: ViaNone, tunnel: "t2", problems: []string{HostNoDNS, HostTunnelDown}},
		"nodns.example.com":    {via: ViaNone, tunnel: "t1", problems: []string{HostNoDNS}},
		"www.shop.example.org": {via: ViaProxy, service: "103", method: HostName},
		"loop.example.com":     {via: ViaProxy},
	} {
		h, ok := got[name]
		if !ok {
			t.Errorf("%s: missing", name)
			continue
		}
		if h.Via != want.via || id(h.Tunnel) != want.tunnel || id(h.Service) != want.service || h.Method != want.method ||
			h.Probable != want.probable || len(h.Candidates) != want.candidates || !slices.Equal(h.Problems, want.problems) {
			t.Errorf("%s = %+v (tunnel %s, service %s)", name, h, id(h.Tunnel), id(h.Service))
		}
	}
	if len(got) != 15 {
		t.Errorf("%d hostnames, want 15 (no DKIM record)", len(got))
	}
	if n := got["node1.example.com"].Node; id(n) != "1" {
		t.Error("a node's name must be recognised")
	}
	if s := got["private.example.com"].Server; id(s) != "13" {
		t.Errorf("private address behind a node: server %v", s)
	}
}

func TestOrigin(t *testing.T) {
	for in, want := range map[string]string{
		"http://10.0.0.5:8080": "10.0.0.5:8080", "https://Web.lan": "web.lan:443", "tcp://10.0.0.5:25565": "10.0.0.5:25565",
		"http://[2001:db8::1]:80": "2001:db8::1:80", "http://localhost:80": "", "http://127.0.0.1:80": "", "http_status:404": "", "unix:/run/x.sock": "", "tcp://10.0.0.5": "", "http://10.0.0.5:99999": "",
	} {
		got := ""
		if h, p, ok := origin(in); ok {
			got = h + ":" + strconv.Itoa(int(p))
		}
		if got != want {
			t.Errorf("origin(%q) = %q, want %q", in, got, want)
		}
	}
}
