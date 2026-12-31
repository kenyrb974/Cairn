package core

import (
	"slices"
	"testing"
	"time"
)

func TestWithManual(t *testing.T) {
	real := Service{Ref: SourceRef{"clientxcms", "main", "1"}, CustomerEmail: "jean@example.com", ServerHint: "11", Status: StatusActive}
	linked, free := Server{Ref: SourceRef{"pterodactyl", "eu", "11"}}, Server{Ref: SourceRef{"pterodactyl", "eu", "12"}}
	jean := Customer{Ref: SourceRef{"clientxcms", "main", "7"}, Email: "jean@example.com"}
	inv := &Inventory{Customers: []Customer{jean}, Services: []Service{real}, Servers: []Server{linked, free},
		Links: LinkServices([]Service{real}, []Server{linked, free}, nil), CollectedAt: time.Unix(1, 0)}
	m := Manual{
		Nodes: []Node{{Ref: ManualRef("m1"), Name: "vps"}},
		Services: []Service{
			{Ref: ManualRef("s1"), CustomerRef: jean.Ref.String(), HostRef: linked.Ref.String()},
			{Ref: ManualRef("s2"), HostRef: free.Ref.String()},
			{Ref: ManualRef("s3"), HostRef: free.Ref.String()},
		},
	}
	out := WithManual(WithManual(inv, m), m) // twice: replaced, not added
	if len(inv.Services) != 1 || len(inv.Links) != 1 || len(inv.Sources) != 0 {
		t.Fatal("the original was changed")
	}
	if len(out.Services) != 4 || len(out.Nodes) != 1 || len(out.Sources) != 1 || out.Services[1].CustomerEmail != jean.Email {
		t.Fatalf("%+v", out)
	}
	want := []Link{{real.Ref, linked.Ref, LinkServerHint}, {ManualRef("s2"), free.Ref, LinkMapping}}
	if !slices.Equal(out.Links, want) {
		t.Errorf("an entry took a server: %+v", out.Links)
	}
	if clean := WithManual(out, Manual{}); len(clean.Services) != 1 || len(clean.Sources) != 0 || len(clean.Links) != 1 {
		t.Errorf("removed entries stay: %+v", clean)
	}
}

func TestOwnServersInInventory(t *testing.T) {
	ref := SourceRef{System: "pterodactyl", Instance: "eu", ID: "1"}
	inv := &Inventory{Servers: []Server{{Ref: ref}, {Ref: SourceRef{System: "pterodactyl", Instance: "eu", ID: "2"}}}}
	out := WithManual(inv, Manual{Own: map[string]OwnUse{ref.String(): {Use: UseTest}}})
	if out.Servers[0].Own == nil || out.Servers[1].Own != nil || inv.Servers[0].Own != nil {
		t.Errorf("%+v from %+v", out.Servers, inv.Servers)
	}
	if again := WithManual(out, Manual{}); again.Servers[0].Own != nil || out.Servers[0].Own == nil {
		t.Error("a use that was taken away stays")
	}
}
