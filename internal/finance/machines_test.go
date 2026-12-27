package finance

import (
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
)

func TestMachines(t *testing.T) {
	s := plain()
	zero := 20.0
	s.RateOverride, s.VariableCostPct = &zero, 5
	s.Pricing = &Pricing{PaymentFee: 12}
	s.Nodes = []NodeCost{{Name: "a", Rent: 3000}, {Name: "b", Rent: 6000, License: 1000}, {Name: "old", Rent: 9999, Until: on("2020-01-01")}}
	s.Recurring = []Recurring{{Name: "domaine", Monthly: 1000}}
	s.Offers = []Offer{{Name: "web", Price: 500, Node: "b", Extra: 50}}
	act := core.StatusActive
	subs := []Subscription{
		{Node: "a", Status: act, Amount: 12000, Cycle: 12}, // 10 € a month
		{Node: "a", Status: act, Amount: 1000, Cycle: 1},
		{Node: "a", Status: core.StatusSuspended, Amount: 1000, Cycle: 1},
		{Offer: "web", Status: act, Amount: 500, Cycle: 1}, // on b by its offer
		{Status: act, Cycle: 1},                            // nowhere, no amount
		{Node: "old", Status: act, Amount: 700, Cycle: 1},  // a machine no longer paid
		{Node: "a", Status: core.StatusCancelled, Amount: 999, Cycle: 1},
	}
	got := Machines(s, subs, on("2026-12-20"))
	if len(got) != 3 || got[0].Name != "b" || got[1].Name != "a" || got[2].Name != "" {
		t.Fatalf("%+v", got)
	}
	a, b, none := got[1], got[0], got[2]
	// 20 € in, 20 % and 5 % off, 1 + 12 cents of fees, 30 € of rent, 3 € of charges.
	if a.Services != 2 || a.Suspended != 1 || a.Income != 2000 || a.Contributions != 400 || a.Fees != 113 || a.General != 300 || a.Net != 2000-400-113-3000-300 {
		t.Errorf("a: %+v", a)
	}
	// The two leave 14,87 €: 18,13 € are missing, so 3 more.
	if a.MustCome != 3 || a.BreakEven != 4418 {
		t.Errorf("a: %d customers, %s", a.MustCome, a.BreakEven)
	}
	if b.Assumed != 1 || b.Extra != 50 || b.Cost != 7000 || b.General != 700 || len(b.Offers) != 1 {
		t.Errorf("b: %+v", b)
	}
	if none.Services != 2 || none.Unpriced != 1 || none.Cost != 0 || none.General != 0 || none.MustCome != 0 {
		t.Errorf("none: %+v", none)
	}
	if len(Machines(s, nil, on("2026-12-20"))) != 2 {
		t.Error("nothing to say of services that do not exist")
	}
	if m := Machines(s, nil, on("2026-12-20"))[0]; m.MustCome != -1 {
		t.Errorf("an empty machine does not know its customers: %+v", m)
	}
}
