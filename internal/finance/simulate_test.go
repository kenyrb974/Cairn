package finance

import (
	"math"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
)

func TestSimulate(t *testing.T) {
	zero := 0.0
	s := &Settings{Regime: "micro", Activity: "bic_services", CreationDate: on("2026-01-01"), RateOverride: &zero,
		Pricing: &Pricing{Margin: 0}, Nodes: []NodeCost{{Name: "eu1", Rent: 5000, Capacity: 10}}, Offers: []Offer{{Name: "Mini", Price: 1000, Node: "eu1", Size: 1, Extra: 200}}}
	today := on("2026-12-10")
	subs := []Subscription{{Offer: "Mini", Status: core.StatusSuspended, Amount: 9000, Cycle: 1}, {Offer: "Autre", Status: core.StatusActive, Amount: 9000, Cycle: 1}}
	for range 9 {
		subs = append(subs, Subscription{Offer: "Mini", Status: core.StatusActive, Amount: 1000, Cycle: 1})
	}
	subs = append(subs, Subscription{Offer: "Mini", Status: core.StatusActive, Amount: 12000, Cycle: 12})
	f, ok := Facts(s, subs, "Mini", today)
	if !ok || f.Customers != 10 || f.Paid != 1000 {
		t.Fatalf("facts = %+v", f)
	}
	if _, ok := Facts(s, subs, "Rien", today); ok {
		t.Error("an unknown offer")
	}

	// 8 € kept today, 10 € at 12 €: two customers out of ten may leave.
	up := Simulate(s, f, Trial{Price: 1200, Existing: true, Leaving: 20, Months: 2}, today)
	if up.KeepNow != 800 || up.KeepNew != 1000 || up.CanLeave != 2 || up.MustCome != 0 || up.NetNew != 500 || !up.NetKnown {
		t.Errorf("raise = %+v", up)
	}
	if up.TotalNow != 16000 || up.TotalNew != 16000 {
		t.Errorf("at the break-even point: %s, %s", up.TotalNow, up.TotalNew)
	}
	// 4 € kept at 6 €: twice as many customers.
	if cut := Simulate(s, f, Trial{Price: 600, Existing: true}, today); cut.MustCome != 10 || cut.CanLeave != 0 || cut.Hopeless {
		t.Errorf("cut = %+v", cut)
	}
	if free := Simulate(s, f, Trial{Price: 200, Existing: true}, today); !free.Hopeless {
		t.Errorf("sold at its own cost: %+v", free)
	}

	// Half price for two months: 5 € given up twice. Over five months, 40 €
	// become 30 €: a third more customers.
	promo := Simulate(s, f, Trial{Price: 1000, Discount: 50, PromoMonths: 2, Arrivals: 1, ArrivalsNew: 2, Stay: 5, Months: 3}, today)
	if promo.PromoCost != 1000 || math.Abs(promo.MoreNeeded-100.0/3) > 0.01 || promo.PromoNever || promo.CanLeave != 0 {
		t.Errorf("promo = %+v", promo)
	}
	// Third month: 10 customers, and one arrival a month, or two of whom the
	// first pair pays the full price.
	if r := promo.Rows[2]; r.Now != 13*800 || r.New != 10*800+2*800+4*300 || r.CustomersNew != 16 {
		t.Errorf("third month = %+v", r)
	}
	if never := Simulate(s, f, Trial{Price: 1000, Discount: 100, PromoMonths: 3, Stay: 3}, today); !never.PromoNever || never.KeepPromo != -200 {
		t.Errorf("gone before paying: %+v", never)
	}
}
