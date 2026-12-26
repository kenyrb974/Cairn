package core

import (
	"errors"
	"net/netip"
	"testing"
)

func TestMovableRecords(t *testing.T) {
	ref := func(sys, id string) SourceRef { return SourceRef{System: sys, Instance: "x", ID: id} }
	ep := netip.MustParseAddrPort
	ip := func(id, name, addr string) IPRecord {
		return IPRecord{Ref: ref("cloudflare", id), Addr: netip.MustParseAddr(addr), Label: name, Zone: "example.net"}
	}
	from := Server{Ref: ref("p", "1"), Endpoints: []netip.AddrPort{ep("203.0.113.1:25565"), ep("203.0.113.1:8123")}}
	to := Server{Ref: ref("p", "2"), Endpoints: []netip.AddrPort{ep("203.0.113.2:25601"), ep("203.0.113.2:25602")}}
	other := Server{Ref: ref("p", "3"), Endpoints: []netip.AddrPort{ep("203.0.113.1:25570")}}
	inv := &Inventory{
		Servers:  []Server{from, to, other},
		Services: []Service{{Ref: ref("b", "s1"), Name: "one"}, {Ref: ref("b", "s3"), Name: "three"}},
		Links:    []Link{{Service: ref("b", "s1"), Server: from.Ref, Method: LinkExternalID}, {Service: ref("b", "s3"), Server: other.Ref, Method: LinkExternalID}},
		Nodes:    []Node{{Ref: ref("p", "n2"), FQDN: "n2.example.net"}, {Ref: ref("p", "n1"), FQDN: "n1.example.net"}},
		Zones:    []Zone{{Ref: ref("cloudflare", "z"), Name: "example.net"}},
		IPs:      []IPRecord{ip("a1", "play.example.net", "203.0.113.1"), ip("a2", "n1.example.net", "203.0.113.1"), ip("a3", "n2.example.net", "203.0.113.2"), ip("a4", "shared.example.net", "203.0.113.1"), ip("a5", "site.example.net", "198.51.100.1")},
		Records: []DNSRecord{
			{Ref: ref("cloudflare", "s1"), Type: "SRV", Name: "_minecraft._tcp.play.example.net", Target: "play.example.net", Port: 25565, Zone: "example.net"},
			{Ref: ref("cloudflare", "s2"), Type: "SRV", Name: "_minecraft._tcp.alias.example.net", Target: "n1.example.net", Port: 25565, Zone: "example.net"},
			{Ref: ref("cloudflare", "s3"), Type: "SRV", Name: "_minecraft._tcp.neighbour.example.net", Target: "n1.example.net", Port: 25570, Zone: "example.net"},
		},
	}
	got := MovableRecords(inv, nil, from, to, map[int]int{25565: 25601})
	// Not the machine, not the name many servers share, not the neighbour.
	names := ""
	for _, m := range got {
		names += m.Type + " " + m.Name + ";"
	}
	if names != "A play.example.net;SRV _minecraft._tcp.alias.example.net;SRV _minecraft._tcp.play.example.net;" {
		t.Fatal(names)
	}
	if got[0].Guess != ep("203.0.113.2:0") || got[2].Guess != ep("203.0.113.2:25601") || !got[0].Sure {
		t.Errorf("%+v", got)
	}
	// Without the ports, nothing is guessed: both servers have two.
	if g := MovableRecords(inv, nil, from, to, nil); g[2].Guess.IsValid() {
		t.Errorf("guessed %v", g[2].Guess)
	}
	moved := map[string]netip.Addr{"play.example.net": netip.MustParseAddr("203.0.113.2")}
	for _, c := range []struct {
		m     RecordMove
		moved map[string]netip.Addr
		want  DNSValue
	}{
		{got[0], moved, DNSValue{Target: "203.0.113.2"}},
		{got[2], moved, DNSValue{"play.example.net", 25601}}, // its name moves with it
		{got[2], nil, DNSValue{"n2.example.net", 25601}},     // its name stays: the machine's
		{got[1], moved, DNSValue{"n2.example.net", 25601}},
	} {
		if v, err := c.m.Target(inv, c.moved, ep("203.0.113.2:25601")); err != nil || v != c.want {
			t.Errorf("%s: %v, %v", c.m.Name, v, err)
		}
	}
	if _, err := got[1].Target(inv, nil, ep("203.0.113.9:25601")); !errors.Is(err, ErrNoName) {
		t.Errorf("no name leads there: %v", err)
	}
}
