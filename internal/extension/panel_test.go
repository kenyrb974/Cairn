package extension

import (
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/tenant"
)

func panelInventory() *core.Inventory {
	r := func(system, id string) core.SourceRef {
		return core.SourceRef{System: system, Instance: "gaming", ID: id}
	}
	return &core.Inventory{
		Customers: []core.Customer{{Ref: r("billing", "alice"), Name: "Alice"}, {Ref: r("billing", "bob"), Name: "Bob"}},
		Services: []core.Service{
			{Ref: r("billing", "1"), CustomerID: "alice", Status: core.StatusActive, Name: "Proxy"},
			{Ref: r("billing", "2"), CustomerID: "alice", Status: core.StatusActive, Name: "Lobby"},
			{Ref: r("billing", "3"), CustomerID: "bob", Status: core.StatusActive, Name: "Bob server"},
		},
		Servers: []core.Server{{Ref: r("pterodactyl", "1"), UUID: "alice-proxy", Name: "Proxy"}, {Ref: r("pterodactyl", "2"), UUID: "alice-lobby", Name: "Lobby"}, {Ref: r("pterodactyl", "3"), UUID: "bob-server", Name: "Bob server"}},
		Links: []core.Link{
			{Service: r("billing", "1"), Server: r("pterodactyl", "1"), Method: core.LinkExternalID},
			{Service: r("billing", "2"), Server: r("pterodactyl", "2"), Method: core.LinkExternalID},
			{Service: r("billing", "3"), Server: r("pterodactyl", "3"), Method: core.LinkExternalID},
		},
	}
}

func TestPanelCustomersAreApart(t *testing.T) {
	inv := panelInventory()
	grants := []PanelGrant{{UUID: "alice-proxy", OwnerExternalID: "alice", Write: true}, {UUID: "alice-lobby", OwnerExternalID: "alice", Write: true}}
	groups := panelCustomers(inv, "gaming", "billing:gaming", grants, time.Now())
	if len(groups) != 1 || groups["billing:gaming:alice"].Name != "Alice" {
		t.Fatalf("unexpected groups: %+v", groups)
	}
	p := groups["billing:gaming:alice"]
	if !p.Writable || len(p.Services) != 2 || p.Services[tenant.ID("billing:gaming:1")] != "alice-proxy" {
		t.Fatalf("incorrect permissions or identities: %+v", p)
	}
	if p.Customer == "billing:gaming:alice" {
		t.Fatal("internal customer reference exposed")
	}
	if got := panelCustomers(inv, "other-panel", "billing:gaming", grants, time.Now()); len(got) != 0 {
		t.Fatal("source binding bypassed")
	}
	if got := panelCustomers(inv, "gaming", "billing:gaming", grants[:1], time.Now()); len(got) != 0 {
		t.Fatal("partial subuser could read all customer networks")
	}
	grants[1].Write = false
	if panelCustomers(inv, "gaming", "billing:gaming", grants, time.Now())["billing:gaming:alice"].Writable {
		t.Fatal("one writable service escalates rights for the whole network")
	}
	grants[0].Write = false
	if len(panelCustomers(inv, "gaming", "billing:gaming", grants, time.Now())) != 1 {
		t.Fatal("read-only access refused")
	}
}

func TestPanelRejectsProbableOrDuplicateOwnership(t *testing.T) {
	inv := panelInventory()
	grants := []PanelGrant{{UUID: "alice-proxy", OwnerExternalID: "alice", Write: true}, {UUID: "alice-lobby", OwnerExternalID: "alice", Write: true}}
	inv.Links[0].Method = core.LinkProbable
	if got := panelCustomers(inv, "gaming", "billing:gaming", grants, time.Now()); len(got) != 0 {
		t.Fatalf("probable ownership accepted: %+v", got)
	}
}
