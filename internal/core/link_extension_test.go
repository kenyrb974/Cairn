package core

import (
	"context"
	"errors"
	"testing"
	"time"
)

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

type fixed struct {
	ref  SourceRef
	kind Kind
	p    *Partial
	err  error
}

func (f fixed) Name() string                              { return f.ref.Instance }
func (f fixed) System() string                            { return f.ref.System }
func (f fixed) Kind() Kind                                { return f.kind }
func (f fixed) Collect(context.Context) (*Partial, error) { return f.p, f.err }

// While a billing system is silent, a server that looks free may be someone's.
func TestExtensionLinksWaitForTheBilling(t *testing.T) {
	srv := Server{Ref: SourceRef{"pterodactyl", "eu", "1"}}
	ext := Service{Ref: SourceRef{SystemExtension, "com.example.x/billing", "a"}, ServerRef: srv.Ref.String()}
	billing := fixed{ref: SourceRef{"clientxcms", "main", ""}, kind: KindBilling, p: &Partial{}}
	links := func(b fixed) int {
		return len(Collect(t.Context(), []Collector{b, fixed{ref: SourceRef{"pterodactyl", "eu", ""}, kind: KindPanel, p: &Partial{Servers: []Server{srv}}},
			fixed{ref: ext.Ref, kind: KindBilling, p: &Partial{Services: []Service{ext}}}}, nil, time.Now).Links)
	}
	if n := links(billing); n != 1 {
		t.Errorf("all answer: %d links", n)
	}
	billing.err = errors.New("down")
	if n := links(billing); n != 0 {
		t.Errorf("billing down: %d links", n)
	}
}
