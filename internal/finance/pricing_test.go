package finance

import (
	"slices"
	"testing"
)

func TestPriceForRates(t *testing.T) {
	// Same cost and margin, the contribution rate alone moves the price.
	for _, c := range []struct {
		rate           float64
		exact, rounded string
	}{
		{10.6, "7.58", "7.99"},
		{15.9, "8.06", "8.49"},
	} {
		got, err := priceFor(500, 30, 20, c.rate+1)
		if err != nil {
			t.Fatal(err)
		}
		if got.Decimal() != c.exact || roundPrice(got, RoundHalf).Decimal() != c.rounded {
			t.Errorf("rate %v: %s then %s, want %s then %s", c.rate, got.Decimal(), roundPrice(got, RoundHalf).Decimal(), c.exact, c.rounded)
		}
	}
	if _, err := priceFor(500, 30, 20, 100); err == nil {
		t.Error("a 100 % rate must have no price")
	}
}

func TestRoundPrice(t *testing.T) {
	for _, c := range []struct {
		in, half, unit Cents
	}{{1, 49, 99}, {49, 49, 99}, {50, 99, 99}, {99, 99, 99}, {100, 149, 199}, {849, 849, 899}, {850, 899, 899}, {900, 949, 999}, {0, 0, 0}} {
		if h, u, n := roundPrice(c.in, RoundHalf), roundPrice(c.in, RoundUnit), roundPrice(c.in, RoundNone); h != c.half || u != c.unit || n != c.in {
			t.Errorf("%d: %d, %d, %d", c.in, h, u, n)
		}
	}
}

func pricingSettings() *Settings {
	m := 50.0
	return &Settings{Regime: "micro", Activity: "bic_services", CreationDate: day("2026-01-10"), VariableCostPct: 1,
		ACRE:    &ACRE{Until: day("2026-12-31"), Rate: 10.6},
		Pricing: &Pricing{Margin: 20, PaymentFee: 25, Rounding: RoundHalf},
		Nodes: []NodeCost{{Name: "game", Rent: 6000, Capacity: 60}, {Name: "web", Rent: 2000, Capacity: 100},
			{Name: "old", Rent: 9900, Until: day("2026-02-01")}},
		Recurring: []Recurring{{Name: "assurance", Monthly: 1600}},
		Offers: []Offer{
			{Name: "calc", Node: "game", Size: 6, PriceMode: PriceCalculated},
			{Name: "forced", Node: "game", Size: 6, Price: 700, Margin: &m, Extra: 100},
			{Name: "bare", Price: 500},
		}}
}

func TestQuotes(t *testing.T) {
	s := pricingSettings()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	q := s.Quotes(day("2026-06-15"), 10.6)
	// A tenth of the 60 € machine, and of the 12 € (60/80 of 16 €) it carries.
	if c := q[0]; c.Machine != 600 || c.General != 120 || c.Cost != 720 || c.Forced || c.Price != c.Computed || c.Net < 144 {
		t.Errorf("calculated: %+v", c)
	}
	if f := q[1]; f.Price != 700 || f.Cost != 820 || f.Margin != 50 || f.Net >= 0 || !f.Below() {
		t.Errorf("forced: %+v", f)
	}
	if b := q[2]; b.Missing != MissingNode || b.Price != 500 || b.Computed != 0 {
		t.Errorf("bare: %+v", b)
	}

	// The end of the ACRE moves the calculated price, never the forced one.
	on, rate, ok := s.NextRate(day("2026-06-15"))
	if !ok || rate != 21.2 || !on.Equal(day("2027-01-01").Time) {
		t.Fatalf("next rate %v %v %v", on, rate, ok)
	}
	after := s.Quotes(day("2026-06-15"), rate)
	if after[0].Price <= q[0].Price || after[1].Price != 700 {
		t.Errorf("after the ACRE: %v then %v, forced %v", q[0].Price, after[0].Price, after[1].Price)
	}
	if _, _, ok := s.NextRate(day("2027-01-01")); ok {
		t.Error("no change is left after the ACRE")
	}
}

// Selling every GB of every machine must bring back every charge.
func TestQuotesCoverAllCosts(t *testing.T) {
	s := pricingSettings()
	s.Offers = []Offer{{Name: "g", Node: "game", Size: 60}, {Name: "w", Node: "web", Size: 100}}
	var sum Cents
	for _, q := range s.Quotes(day("2026-06-15"), 10.6) {
		sum += q.Cost
	}
	if sum != 6000+2000+1600 {
		t.Errorf("costs shared: %s", sum)
	}
}

func TestValidatePricing(t *testing.T) {
	for name, change := range map[string]func(*Settings){
		"no pricing":  func(s *Settings) { s.Pricing = nil },
		"no size":     func(s *Settings) { s.Offers[0].Size = 0 },
		"no capacity": func(s *Settings) { s.Nodes[0].Capacity = 0 },
		"mode":        func(s *Settings) { s.Offers[0].PriceMode = "auto" },
		"rounding":    func(s *Settings) { s.Pricing.Rounding = "95" },
		"margin":      func(s *Settings) { s.Pricing.Margin = -1 },
	} {
		s := pricingSettings()
		change(s)
		if s.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Settings written before prices existed stay valid.
	if _, err := ParseSettings([]byte(`{"regime":"micro","activity":"bic_services","creation_date":"2025-01-01",
		"nodes":[{"name":"a","rent":"10"}],"offers":[{"name":"o","price":"8","node":"a"}]}`), "old"); err != nil {
		t.Error(err)
	}
}

func TestURSSAFDueTellsTurnoverAndRates(t *testing.T) {
	s := pricingSettings()
	s.ACRE.Until = day("2026-08-31")
	s.Dues = &DuesSettings{Contributions: Quarterly, Since: day("2026-07-01")}
	entries := []Entry{{Kind: Receipt, Date: day("2026-07-05"), Amount: 10000}, {Kind: Receipt, Date: day("2026-09-05"), Amount: 20000}, {Kind: Receipt, Date: day("2026-09-06"), Amount: -1000}}
	d := BuildDues(nil, nil, s, entries, day("2026-10-02"))[0]
	if d.Turnover != 29000 || d.Amount != 1060+4028 || !slices.Equal(d.Rates, []float64{10.6, 21.2}) {
		t.Errorf("%+v", d)
	}
}

func TestPayback(t *testing.T) {
	s := &Settings{Activity: "bic_services", CreationDate: day("2026-01-01")}
	entries := []Entry{{Kind: Purchase, Date: day("2026-01-05"), Amount: 100000}}
	if _, ok := BuildPayback(entries, s, day("2026-01-20")); ok {
		t.Error("no month is over yet")
	}
	for _, d := range []string{"2026-02-01", "2026-03-01", "2026-04-01"} {
		entries = append(entries, Entry{Kind: Receipt, Date: day(d), Amount: 10000})
	}
	p, ok := BuildPayback(entries, s, day("2026-05-20"))
	// 78.80 € a month left of 1000 - 3 × 78.80 €.
	if !ok || p.Pace != 7880 || p.Balance != -76360 || p.Months != 10 || p.PaidOff() {
		t.Errorf("%+v", p)
	}
	entries[0].Amount = 100
	if p, _ := BuildPayback(entries, s, day("2026-05-20")); !p.PaidOff() || p.Months != 0 {
		t.Errorf("%+v", p)
	}
}
