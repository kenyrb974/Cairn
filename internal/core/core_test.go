package core

import (
	"context"
	"errors"
	"testing"
	"time"
)

func ref(sys, id string) SourceRef { return SourceRef{System: sys, Instance: "x", ID: id} }

func TestLinkRulesOrder(t *testing.T) {
	services := []Service{
		{Ref: ref("clientxcms", "1"), PanelType: "pterodactyl"},                       // external_id
		{Ref: ref("clientxcms", "2"), PanelType: "pterodactyl", ServerHint: "20"},     // hint
		{Ref: ref("clientxcms", "3"), CustomerEmail: "c@example.com", Name: "Survie"}, // probable
		{Ref: ref("clientxcms", "4")},                                                 // mapping
		{Ref: ref("clientxcms", "5"), PanelType: "pterodactyl"},                       // none
	}
	servers := []Server{
		{Ref: ref("pterodactyl", "10"), ExternalID: "1"},
		{Ref: ref("pelican", "11"), ExternalID: "1"}, // other panel family: ignored
		{Ref: ref("pterodactyl", "20")},
		{Ref: ref("pterodactyl", "30"), OwnerEmail: "C@example.com", Name: "survie"},
		{Ref: ref("pterodactyl", "40")},
	}
	m := Mapping{ref("clientxcms", "4").String(): ref("pterodactyl", "40").String()}
	got := map[string]Link{}
	for _, l := range LinkServices(services, servers, m) {
		got[l.Service.ID] = l
	}
	want := map[string]struct{ server, method string }{
		"1": {"10", LinkExternalID},
		"2": {"20", LinkServerHint},
		"3": {"30", LinkProbable},
		"4": {"40", LinkMapping},
	}
	if len(got) != len(want) {
		t.Fatalf("links = %+v", got)
	}
	for id, w := range want {
		if got[id].Server.ID != w.server || got[id].Method != w.method {
			t.Errorf("service %s: got %+v, want %v", id, got[id], w)
		}
	}
	if got["3"].Safe() {
		t.Error("probable link must not be safe")
	}
}

func TestAmbiguousExternalIDIsNotLinked(t *testing.T) {
	services := []Service{{Ref: ref("clientxcms", "1")}}
	servers := []Server{{Ref: ref("pterodactyl", "10"), ExternalID: "1"}, {Ref: ref("pterodactyl", "11"), ExternalID: "1"}}
	if l := LinkServices(services, servers, nil); len(l) != 0 {
		t.Fatalf("expected no link, got %+v", l)
	}
}

type fakeCollector struct {
	name string
	p    *Partial
	err  error
}

func (f fakeCollector) Name() string                              { return f.name }
func (f fakeCollector) System() string                            { return "pterodactyl" }
func (f fakeCollector) Kind() Kind                                { return KindPanel }
func (f fakeCollector) Collect(context.Context) (*Partial, error) { return f.p, f.err }

func TestCollectKeepsGoingWhenASourceFails(t *testing.T) {
	ok := fakeCollector{name: "eu", p: &Partial{
		Servers: []Server{{Ref: SourceRef{"pterodactyl", "eu", "1"}, Suspended: true}, {Ref: SourceRef{"pterodactyl", "eu", "2"}}},
		Nodes:   []Node{{Ref: SourceRef{"pterodactyl", "eu", "1"}, AllocationsTotal: 4, AllocationsUsed: 3}},
	}}
	bad := fakeCollector{name: "us", err: errors.New("HTTP 403")}
	inv := Collect(context.Background(), []Collector{ok, bad}, nil, func() time.Time { return time.Unix(0, 0) })
	if len(inv.Errors) != 1 || inv.Errors[0].Source != "us" {
		t.Fatalf("errors = %+v", inv.Errors)
	}
	st := ComputeStats(inv)
	if len(st.Sources) != 2 {
		t.Fatalf("sources = %+v", st.Sources)
	}
	eu := st.Sources[0]
	if eu.Servers != 2 || eu.ServersSuspended != 1 || eu.Nodes != 1 || eu.AllocationsUsed != 3 || eu.AllocationsTotal != 4 {
		t.Errorf("eu stats = %+v", eu)
	}
	if st.Sources[1].OK {
		t.Error("us should be marked failed")
	}
}

func TestServerClaimedTwiceIsNotLinked(t *testing.T) {
	services := []Service{
		{Ref: SourceRef{"clientxcms", "main", "42"}, PanelType: "pterodactyl"},
		{Ref: SourceRef{"whmcs", "old", "42"}, PanelType: "pterodactyl"},
	}
	servers := []Server{{Ref: ref("pterodactyl", "10"), ExternalID: "42"}}
	if l := LinkServices(services, servers, nil); len(l) != 0 {
		t.Fatalf("expected no link, got %+v", l)
	}
}

// A button that would only answer "not possible" must not be shown.
func TestCanOnServers(t *testing.T) {
	for system, want := range map[string]bool{"pterodactyl": true, "pelican": true, "proxmox": true, SystemPufferPanel: true, SystemExtension: false} {
		if got := (Server{Ref: SourceRef{System: system}}).Can(DoesRestart); got != want {
			t.Errorf("%s: %v", system, got)
		}
	}
	for _, what := range []string{DoesBackups, DoesMove} {
		if (Server{Ref: SourceRef{System: SystemPufferPanel}}).Can(what) {
			t.Errorf("PufferPanel: %s", what)
		}
	}
	if !(Server{Ref: SourceRef{System: SystemExtension}, Does: []string{DoesRestart}}).Can(DoesRestart) {
		t.Error("an extension that may restart")
	}
}
