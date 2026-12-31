package finance

import (
	"math"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
)

func TestByOffer(t *testing.T) {
	s := plain()
	rate := 20.0
	s.RateOverride, s.VariableCostPct = &rate, 5
	s.Pricing = &Pricing{PaymentFee: 10}
	s.Nodes = []NodeCost{{Name: "a", Inventory: "pterodactyl:p:1", Rent: 4000}, {Name: "web", Rent: 4000, Capacity: 100}, {Name: "old", Rent: 9999, Until: on("2020-01-01")}}
	s.Recurring = []Recurring{{Name: "domaine", Monthly: 800}}
	s.Offers = []Offer{{Name: "big", Category: "jeux", Node: "a", Extra: 50}, {Name: "small", Category: " jeux "}, {Name: "site", Category: "web", Node: "web", Size: 10}, {Name: "domain"}}
	ref := func(sys, id string) core.SourceRef { return core.SourceRef{System: sys, Instance: "p", ID: id} }
	inv := &core.Inventory{
		Nodes:   []core.Node{{Ref: ref("pterodactyl", "1"), Resources: &core.Resources{MemoryLimit: 40 << 10}}},
		Servers: []core.Server{{Ref: ref("pterodactyl", "11"), NodeID: "1", Size: &core.Size{Memory: 10 << 10}}, {Ref: ref("pterodactyl", "12"), NodeID: "1", Size: &core.Size{Memory: 2 << 10}}},
		Links: []core.Link{{Service: ref("clientxcms", "1"), Server: ref("pterodactyl", "11"), Method: core.LinkExternalID}, {Service: ref("clientxcms", "2"), Server: ref("pterodactyl", "12"), Method: core.LinkExternalID},
			{Service: ref("clientxcms", "3"), Server: ref("pterodactyl", "12"), Method: core.LinkProbable}},
	}
	sub := func(id, offer, node string, st core.ServiceStatus, amount Cents) Subscription {
		return Subscription{Service: "clientxcms:p:" + id, Name: id, Offer: offer, Node: node, Status: st, Amount: amount, Cycle: 1}
	}
	subs := []Subscription{sub("1", "big", "a", core.StatusActive, 1000), sub("2", "small", "a", core.StatusActive, 1000), sub("3", "small", "a", core.StatusActive, 0),
		sub("4", "site", "", core.StatusActive, 500), sub("5", "domain", "", core.StatusActive, 200), sub("6", "big", "a", core.StatusSuspended, 1000), sub("7", "domain", "old", core.StatusActive, 100)}
	rep := ByOffer(inv, s, subs, on("2026-12-20"))
	got := map[string]ServiceResult{}
	for _, r := range rep.Services {
		got[r.Name] = r
	}
	if len(got) != 6 {
		t.Fatalf("%d services", len(got))
	}
	// 10 GB of 40: a quarter of the machine and of its 4 € of charges.
	if r := got["1"]; r.Share != ShareServer || r.Machine != 1000 || r.General != 100 || r.Fees != 60 || r.Net != 1000-200-60-50-1000-100 {
		t.Errorf("1: %+v", r)
	}
	// A probable link does not tell the size.
	if r := got["3"]; r.Share != "" || r.Priced || r.Machine != 0 || r.Fees != 0 {
		t.Errorf("3: %+v", r)
	}
	if r := got["4"]; r.Share != ShareOffer || r.Machine != 400 || r.General != 40 || r.Node != "web" {
		t.Errorf("4: %+v", r)
	}
	if r := got["7"]; r.Node != "" || r.Machine != 0 {
		t.Errorf("a machine no longer paid: %+v", r)
	}
	// 12 GB of 40 and 10 of 100 are sold.
	if u := rep.Unsold; len(u) != 2 || math.Round(u[0].Pct) != 70 || u[0].Unshared != 1 || u[1].Unshared != 0 || u[0].Cost != 4400-1000-100-200-20 || math.Round(u[1].Pct) != 90 || u[1].Cost != 3960 {
		t.Errorf("unsold: %+v", u)
	}
	if o := rep.Offers[0]; o.Offer != "big" || o.Services != 1 || o.Losing != 1 {
		t.Errorf("the least profitable first: %+v", o)
	}
	cats := map[string]GroupResult{}
	var net Cents
	for _, c := range rep.Categories {
		cats[c.Category] = c
		net += c.Net
	}
	if c := cats["jeux"]; len(cats) != 3 || c.Services != 3 || c.Unpriced != 1 || c.Unshared != 1 || net != rep.Total.Net {
		t.Errorf("categories: %+v", rep.Categories)
	}

	// Sold twice, the machine is still paid once.
	s.Nodes[0].Capacity = 6
	rep = ByOffer(inv, s, subs[:2], on("2026-12-20"))
	if sum := rep.Total.Machine; sum != 4000 || len(rep.Unsold) != 1 {
		t.Errorf("oversold: %s, %+v", sum, rep.Unsold)
	}
}
