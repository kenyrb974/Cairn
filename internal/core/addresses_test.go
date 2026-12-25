package core

import (
	"encoding/json"
	"net/netip"
	"reflect"
	"testing"
	"time"
)

func addressInventory() *Inventory {
	bill := func(id string) SourceRef { return SourceRef{"whmcs", "main", id} }
	pt := func(id string) SourceRef { return SourceRef{"pterodactyl", "eu", id} }
	ip := func(s string) []netip.Addr { return []netip.Addr{netip.MustParseAddr(s)} }
	ep := func(s ...string) (out []netip.AddrPort) {
		for _, v := range s {
			out = append(out, netip.MustParseAddrPort(v))
		}
		return
	}
	return &Inventory{
		Sources:   []SourceInfo{{Name: "main", System: "whmcs", Kind: KindBilling, OK: true}, {Name: "eu", System: "pterodactyl", Kind: KindPanel, OK: true}},
		Customers: []Customer{{Ref: bill("1"), Email: "a@example.net"}, {Ref: bill("2"), Email: "b@example.net"}, {Ref: ManualRef("a2"), Email: "A@example.net"}},
		Services: []Service{
			{Ref: bill("10"), CustomerID: "1", Status: StatusActive, IPs: ip("203.0.113.10")},                           // game service, told by its server
			{Ref: bill("20"), CustomerEmail: "b@example.net", Status: StatusActive, IPs: ip("203.0.113.20")},            // VPS
			{Ref: bill("21"), CustomerEmail: "a@example.net", Status: StatusActive, IPs: ip("203.0.113.21")},            // VPS
			{Ref: bill("22"), CustomerEmail: "b@example.net", Status: StatusCancelled, IPs: ip("203.0.113.21")},         // gave it back
			{Ref: bill("23"), CustomerEmail: "b@example.net", Status: StatusActive, IPs: ip("::ffff:203.0.113.23")},     // VPS
			{Ref: ManualRef("s"), CustomerRef: ManualRef("a2").String(), Status: StatusActive, IPs: ip("203.0.113.21")}, // same person
		},
		Servers: []Server{
			{Ref: pt("1"), OwnerEmail: "a@example.net", NodeID: "1", IPs: ip("203.0.113.10"), Endpoints: ep("203.0.113.10:25565", "203.0.113.10:25566")},
			{Ref: pt("2"), OwnerEmail: "b@example.net", NodeID: "1", IPs: ip("203.0.113.10"), Endpoints: ep("203.0.113.10:25570")},
		},
		Nodes:  []Node{{Ref: pt("1"), FQDN: "n1.example.net"}, {Ref: pt("2"), FQDN: "203.0.113.12"}},
		IPs:    []IPRecord{{Addr: netip.MustParseAddr("203.0.113.10"), Label: "N1.example.net."}, {Addr: netip.MustParseAddr("203.0.113.99"), Label: "old.example.net"}},
		Links:  []Link{{Service: bill("10"), Server: pt("1"), Method: LinkMapping}},
		Ranges: []IPRange{{ID: "r", Name: "r", Prefix: netip.MustParsePrefix("203.0.113.0/24"), Gateway: netip.MustParseAddr("203.0.113.1")}},
	}
}

func TestAddressStates(t *testing.T) {
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	inv := addressInventory()
	a := netip.MustParseAddr
	inv.Reserved = []IPReservation{
		{Addr: a("203.0.113.2"), Label: "router"},
		{Addr: a("203.0.113.3"), Label: "today", Until: now},
		{Addr: a("203.0.113.4"), Label: "over", Until: now.AddDate(0, 0, -1)},
		{Addr: a("203.0.113.12"), Label: "node", Host: "pterodactyl:eu:2"},
		{Addr: a("203.0.113.20"), Label: "b", Customer: "whmcs:main:2"},
	}
	b := NewAddressBook(inv, now)
	for ip, want := range map[string]string{
		"203.0.113.0": AddrEdge, "203.0.113.255": AddrEdge, "203.0.113.1": AddrGateway, "203.0.113.2": AddrReserved, "203.0.113.3": AddrReserved,
		"203.0.113.4": AddrFree, "203.0.113.5": AddrFree, "203.0.113.10": AddrUsed, "203.0.113.12": AddrUsed, "203.0.113.20": AddrUsed,
		"203.0.113.21": AddrUsed, "203.0.113.23": AddrUsed, "203.0.113.99": AddrDNS,
	} {
		if got := b.At(a(ip)); got.State != want {
			t.Errorf("%s: %s, want %s (%+v)", ip, got.State, want, got.Conflicts)
		}
	}
	if c := b.Conflicts(); len(c) != 0 {
		t.Errorf("sharing an address by port, or the same customer twice, is no conflict: %+v", c)
	}
	if n, ok := b.NextFree(b.Ranges[0]); !ok || n != a("203.0.113.4") {
		t.Errorf("next free: %v %v", n, ok)
	}
	if uses := b.At(a("203.0.113.10")).Uses; len(uses) != 3 { // two servers and their node
		t.Errorf("uses: %+v", uses)
	}
}

func TestAddressConflicts(t *testing.T) {
	a := netip.MustParseAddr
	for name, c := range map[string]struct {
		change func(*Inventory)
		addr   string
		port   uint16
		res    bool
	}{
		"same port":      {func(i *Inventory) { i.Servers[1].Endpoints[0] = netip.MustParseAddrPort("203.0.113.10:25566") }, "203.0.113.10", 25566, false},
		"two VPS":        {func(i *Inventory) { i.Services[2].IPs = i.Services[1].IPs }, "203.0.113.20", 0, false},
		"VPS and server": {func(i *Inventory) { i.Services[1].IPs = i.Services[0].IPs }, "203.0.113.10", 0, false},
		"rented machine": {func(i *Inventory) {
			i.Nodes = append(i.Nodes, Node{Ref: ManualRef("m"), FQDN: "203.0.113.20", Machine: &Machine{CustomerRef: "whmcs:main:1"}})
		}, "203.0.113.20", 0, false},
		"reserved for another": {func(i *Inventory) {
			i.Reserved = []IPReservation{{Addr: a("203.0.113.20"), Customer: "whmcs:main:1"}}
		}, "203.0.113.20", 0, true},
		"reserved for nobody named": {func(i *Inventory) { i.Reserved = []IPReservation{{Addr: a("203.0.113.12"), Label: "x"}} }, "203.0.113.12", 0, true},
	} {
		inv := addressInventory()
		c.change(inv)
		got := NewAddressBook(inv, time.Now()).Conflicts()
		// "VPS and server" meets the servers of two customers: one or two lines.
		if len(got) == 0 || got[0].Addr != a(c.addr) || got[0].Port != c.port || got[0].Reserved != c.res {
			t.Errorf("%s: %+v", name, got)
		}
		inv.Ranges = nil
		if got := NewAddressBook(inv, time.Now()).Conflicts(); len(got) != 0 {
			t.Errorf("%s: judged outside the declared ranges", name)
		}
	}
}

func TestRangeEnds(t *testing.T) {
	for _, c := range []struct {
		prefix, first, last string
		size                int
	}{
		{"203.0.113.8/29", "203.0.113.9", "203.0.113.15", 8},
		{"203.0.113.8/31", "203.0.113.8", "203.0.113.9", 2},
		{"203.0.113.8/32", "203.0.113.8", "203.0.113.8", 1},
		{"10.0.0.0/8", "10.0.0.1", "10.255.255.255", 1 << 24},
		{"2001:db8::/64", "2001:db8::1", "2001:db8::ffff:ffff:ffff:ffff", 0},
		{"2001:db8::1/128", "2001:db8::1", "2001:db8::1", 1},
	} {
		r := IPRange{ID: "x", Prefix: netip.MustParsePrefix(c.prefix)}
		b := NewAddressBook(&Inventory{Ranges: []IPRange{r}}, time.Now())
		next, _ := b.NextFree(r)
		if next.String() != c.first || r.Last().String() != c.last || r.Size() != c.size {
			t.Errorf("%s: %s %s %d", c.prefix, next, r.Last(), r.Size())
		}
	}
	// Full: nothing is offered.
	r := IPRange{Prefix: netip.MustParsePrefix("203.0.113.8/32")}
	inv := &Inventory{Ranges: []IPRange{r}, Reserved: []IPReservation{{Addr: r.Prefix.Addr(), Label: "x"}}}
	if a, ok := NewAddressBook(inv, time.Now()).NextFree(r); ok {
		t.Errorf("full range offers %s", a)
	}
}

// The inventory is stored as JSON, ranges without a gateway included.
func TestAddressesSurviveStorage(t *testing.T) {
	inv := addressInventory()
	inv.Ranges = append(inv.Ranges, IPRange{ID: "six", Prefix: netip.MustParsePrefix("2001:db8::/64")})
	inv.Reserved = []IPReservation{{Addr: netip.MustParseAddr("2001:db8::5"), Label: "x"}}
	raw, err := json.Marshal(inv)
	if err != nil {
		t.Fatal(err)
	}
	var back Inventory
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.Ranges, inv.Ranges) || !reflect.DeepEqual(back.Reserved, inv.Reserved) {
		t.Errorf("changed: %+v %+v", back.Ranges, back.Reserved)
	}
}
