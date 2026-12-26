package core

import "testing"

func TestExtensionServersAreLinkedByHandOnly(t *testing.T) {
	svc := Service{Ref: SourceRef{"clientxcms", "main", "12"}, Name: "game", CustomerEmail: "a@example.net", ServerHint: "5"}
	ext := Server{Ref: SourceRef{SystemExtension, "com.example.x", "5"}, Name: "game", OwnerEmail: "a@example.net", ExternalID: "12"}
	if l := LinkServices([]Service{svc}, []Server{ext}, nil); len(l) != 0 {
		t.Fatalf("linked alone: %+v", l)
	}
	l := LinkServices([]Service{svc}, []Server{ext}, Mapping{svc.Ref.String(): ext.Ref.String()})
	if len(l) != 1 || l[0].Method != LinkMapping {
		t.Fatalf("mapping: %+v", l)
	}
	// It does not blur the link of a real server either.
	real := Server{Ref: SourceRef{"pterodactyl", "eu", "5"}}
	if l := LinkServices([]Service{svc}, []Server{ext, real}, nil); len(l) != 1 || l[0].Server != real.Ref {
		t.Fatalf("real server: %+v", l)
	}
}

// An extension allowed to link gives its services servers that are nobody's.
func TestExtensionServicesTakeFreeServersOnly(t *testing.T) {
	srv := func(id string) Server {
		return Server{Ref: SourceRef{"pterodactyl", "eu", id}, Name: id, OwnerEmail: "a@example.net"}
	}
	ours := func(id, server string) Service {
		return Service{Ref: SourceRef{SystemExtension, "com.example.x/billing", id}, Name: id, CustomerEmail: "a@example.net", ServerRef: server}
	}
	servers := []Server{srv("1"), srv("2"), srv("3"), {Ref: SourceRef{"pterodactyl", "eu", "4"}, ExternalID: "9"}}
	real := Service{Ref: SourceRef{"clientxcms", "main", "12"}, ServerHint: "1"}
	links := LinkServices([]Service{
		ours("a", "pterodactyl:eu:1"), // someone's
		ours("b", "pterodactyl:eu:2"),
		ours("c", "pterodactyl:eu:3"), ours("d", "pterodactyl:eu:3"), // both want it
		ours("9", ""), // the number another billing system uses
		ours("2", ""), // same name and owner: not enough
		real,
	}, servers, nil)
	if len(links) != 2 || links[0].Service != real.Ref || links[1].Service.ID != "b" || links[1].Server.ID != "2" || links[1].Method != LinkExtension {
		t.Fatalf("%+v", links)
	}
	// What a person links or types wins.
	b := ours("b", "pterodactyl:eu:2")
	if l := LinkServices([]Service{b}, servers, Mapping{b.Ref.String(): "pterodactyl:eu:3"}); len(l) != 1 || l[0].Method != LinkMapping {
		t.Errorf("mapping: %+v", l)
	}
	typed := Service{Ref: SourceRef{ManualSystem, ManualSource, "m1"}, Name: "typed", HostRef: "pterodactyl:eu:2"}
	inv := &Inventory{Services: []Service{b}, Servers: servers, Links: LinkServices([]Service{b}, servers, nil)}
	if out := WithManual(inv, Manual{Services: []Service{typed}}); len(out.Links) != 1 || out.Links[0].Service != typed.Ref {
		t.Errorf("typed: %+v", out.Links)
	}
}
