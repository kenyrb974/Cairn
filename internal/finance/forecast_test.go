package finance

import (
	"slices"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

func pay(seq int64, day string, amount Cents, services ...string) Entry {
	return Entry{Seq: seq, Kind: Receipt, Date: on(day), Amount: amount, Party: "Alice <alice@example.net>", Method: "card", Reference: "F" + day, Source: "cx:main", ExternalID: day + string(rune('a'+seq)), Services: services}
}

func service(id string, st core.ServiceStatus, due, created string) core.Service {
	s := core.Service{Ref: core.SourceRef{System: "cx", Instance: "main", ID: id}, Name: "s" + id, CustomerEmail: "alice@example.net", Product: "p1", Status: st}
	if due != "" {
		s.DueDate = on(due).Time
	}
	if created != "" {
		s.CreatedAt = on(created).Time
	}
	return s
}

func shop(ok bool, services ...core.Service) *core.Inventory {
	return &core.Inventory{Services: services, Sources: []core.SourceInfo{{Name: "main", System: "cx", Kind: core.KindBilling, OK: ok}},
		Customers: []core.Customer{{Email: "alice@example.net", Name: "Alice"}}}
}

func plain() *Settings {
	return &Settings{Regime: "micro", Activity: "bic_services", CreationDate: on("2026-01-01"), Dues: &DuesSettings{Contributions: Monthly, Since: on("2026-06-01")},
		Offers: []Offer{{Name: "Mini", Price: 1000, Products: []string{"cx:main:p1"}}}}
}

func TestSubscriptions(t *testing.T) {
	inv := shop(true, service("1", core.StatusActive, "2026-12-20", ""), service("2", core.StatusActive, "2027-06-10", ""), service("3", core.StatusActive, "", ""),
		service("4", core.StatusActive, "2027-01-05", ""), service("5", core.StatusActive, "2027-01-08", ""), service("6", core.StatusActive, "2027-01-28", ""))
	entries := []Entry{pay(1, "2026-10-20", 900, "cx:main:1"), pay(2, "2026-11-20", 1200, "cx:main:1"), pay(3, "2026-06-10", 9600, "cx:main:2"),
		pay(4, "2026-12-05", 3000, "cx:main:4", "cx:main:9"), pay(5, "2026-12-08", 700, "cx:main:5"),
		{Seq: 6, Kind: Receipt, Date: on("2026-12-09"), Amount: -700, Refunds: 5, Source: "cx:main"},
		pay(7, "2027-01-01", 5000, "cx:main:1"),                                                                                 // not yet
		pay(8, "2026-10-28", 900, "cx:main:6"), pay(9, "2026-11-28", 900, "cx:main:6"), pay(10, "2026-12-09", 900, "cx:main:6")} // three weeks ahead
	got := Subscriptions(inv, entries, plain(), on("2026-12-10"), time.UTC)
	want := []struct {
		amount Cents
		cycle  int
		basis  string
	}{{1200, 1, BasisPaid}, {9600, 12, BasisPaid}, {1000, 1, BasisOffer}, {1500, 1, BasisPaid}, {1000, 1, BasisOffer}, {900, 1, BasisPaid}}
	for i, w := range want {
		if g := got[i]; g.Amount != w.amount || g.Cycle != w.cycle || g.Basis != w.basis || g.Offer != "Mini" || g.Customer != "Alice" {
			t.Errorf("service %d: %+v, want %+v", i+1, g, w)
		}
	}
	if m := got[1].Monthly(); m != 800 {
		t.Errorf("yearly payment: %s a month", m)
	}
}

func TestCashToday(t *testing.T) {
	s := plain()
	if _, ok := CashToday(s, nil, nil, on("2026-12-10")); ok {
		t.Error("a balance out of nowhere")
	}
	s.Cash = &CashPoint{Balance: 100000, On: on("2026-10-15")}
	s.VariableCostPct = 10
	s.Nodes = []NodeCost{{Name: "eu1", Rent: 5000}}
	s.Recurring = []Recurring{{Name: "Banque", Monthly: 900}, {Name: "Assurance", Monthly: 700}}
	bills := []Bill{{ID: "b", Kind: Purchase, Party: "Assureur", Amount: 2100, Due: on("2026-10-01"), Repeat: Quarterly, Planned: "Assurance"}}
	entries := []Entry{
		pay(1, "2026-10-15", 9999), // already in the balance
		pay(2, "2026-11-02", 2000),
		{Seq: 3, Kind: Purchase, Date: on("2026-11-03"), Amount: 5100, Planned: "eu1"}, // the rent of November, as it was really paid
		{Seq: 4, Kind: Levy, Date: on("2026-11-30"), Amount: 400},
		pay(5, "2026-12-11", 7777), // tomorrow
	}
	// 1000 + 20 - 2 - 51 - 4, then the rent of December and two months of bank.
	want := Cents(100000 + 2000 - 200 - 5100 - 400 - 5000 - 1800)
	if got, ok := CashToday(s, bills, entries, on("2026-12-10")); !ok || got != want {
		t.Errorf("cash = %s, want %s", got, want)
	}
}

func TestForecast(t *testing.T) {
	s := plain()
	s.Dues.Since = on("2026-11-01")
	s.VariableCostPct = 2
	s.Nodes = []NodeCost{{Name: "eu1", Rent: 5000, Until: on("2027-01-31")}}
	today := on("2026-12-10")
	inv := shop(true, service("1", core.StatusActive, "2026-12-31", ""), service("2", core.StatusActive, "2026-12-12", ""), service("3", core.StatusSuspended, "2026-12-15", ""), service("4", core.StatusActive, "2027-06-01", ""))
	entries := []Entry{
		pay(1, "2026-11-30", 10000, "cx:main:1"), pay(2, "2026-11-12", 3000, "cx:main:2"), pay(3, "2026-11-15", 4000, "cx:main:3"), pay(4, "2026-06-01", 60000, "cx:main:4"),
		{Seq: 5, Kind: Purchase, Date: on("2026-11-05"), Amount: 1500, Party: "x"}, {Seq: 6, Kind: Purchase, Date: on("2026-12-02"), Amount: 200, Party: "x"},
	}
	recv := []Receivables{{Source: "cx:main", ReadAt: today.Time, Invoices: []OpenInvoice{
		{Source: "cx:main", ExternalID: "i2", Party: "Alice", Amount: 3000, Due: on("2026-12-12"), Services: []string{"cx:main:2"}},
		{Source: "cx:main", ExternalID: "late", Party: "Bob", Amount: 800, Due: on("2026-12-01")},
		{Source: "cx:main", ExternalID: "lost", Party: "Carl", Amount: 900, Due: on("2026-09-01")},
	}}}
	bills := []Bill{{ID: "ovh", Kind: Purchase, Party: "OVH", Amount: 7000, Due: on("2026-12-05")}, {ID: "own", Kind: Receipt, Party: "Mairie", Amount: 500, Due: on("2027-02-10")}}
	f := BuildForecast(ForecastInput{Settings: s, Entries: entries, Bills: bills, Receivables: recv, Subs: Subscriptions(inv, entries, s, today, time.UTC),
		Today: today, Months: 2, Start: 10000, Loss: 10})
	if len(f.Months) != 3 || f.Doubtful != 900 || f.Unpriced != 0 || !f.LevyScheduled {
		t.Fatalf("forecast = %+v", f)
	}
	dec, jan, feb := f.Months[0], f.Months[1], f.Months[2]
	// December: service 1 renews on the 31st; service 2 is the open invoice.
	if dec.Renewals != 10000 || dec.Invoices != 3000 || dec.Fees != 260 || dec.Bills != 7000 || dec.Charges != 0 || dec.Purchases != 300 {
		t.Errorf("december = %+v", dec)
	}
	// November is declared in December: 170 € at 21.2 %.
	if dec.Levies != Cents(17000).MulPct(21.2) {
		t.Errorf("december levies = %s", dec.Levies)
	}
	if jan.Renewals != 13000 || jan.Invoices != 800 || jan.Charges != 5000 || jan.Levies != Cents(13000).MulPct(21.2) || jan.Purchases != 500 {
		t.Errorf("january = %+v", jan)
	}
	if feb.Renewals != 13000 || feb.Invoices != 500 || feb.Charges != 0 || feb.Levies != Cents(13800).MulPct(21.2) {
		t.Errorf("february = %+v (the 31st becomes the 28th, the machine is given back)", feb)
	}
	if want := f.Start + dec.In() - dec.Out() + jan.In() - jan.Out() + feb.In() - feb.Out(); feb.End != want {
		t.Errorf("end = %s, want %s", feb.End, want)
	}
	if feb.Cautious >= feb.End || dec.Cautious >= dec.End {
		t.Errorf("cautious = %s, %s", dec.Cautious, feb.Cautious)
	}
	// The late bill counts today, before anything comes in.
	if f.Movements[0].Label != "OVH" || !f.Movements[0].Late || !f.Movements[0].Date.Equal(today.Time) {
		t.Errorf("first movement = %+v", f.Movements[0])
	}
	// On the 31st the contributions leave before the renewal comes in.
	if f.Low.Balance != 10000-7000-300+3000-60-3604 || !f.Low.Date.Equal(on("2026-12-31").Time) {
		t.Errorf("low = %+v", f.Low)
	}
	// Without a rule, contributions are still set aside, month by month.
	s.Dues = nil
	if g := BuildForecast(ForecastInput{Settings: s, Entries: entries, Subs: Subscriptions(inv, entries, s, today, time.UTC), Today: today, Months: 2}); g.LevyScheduled || !slices.ContainsFunc(g.Movements, func(m Movement) bool { return m.Kind == MoveLevy }) {
		t.Errorf("without rules: %+v", g)
	}
}

func TestUsualPurchases(t *testing.T) {
	today := on("2026-12-10")
	buy := func(day string, amount Cents) Entry { return Entry{Kind: Purchase, Date: on(day), Amount: amount} }
	planned := buy("2026-11-02", 9999)
	planned.Planned = "eu1"
	old := buy("2026-01-02", 60000)
	if usual, spent := usualPurchases([]Entry{old, buy("2026-09-30", 300), buy("2026-11-02", 600), planned, buy("2026-12-01", 50)}, today); usual != 300 || spent != 50 {
		t.Errorf("usual = %s, spent %s", usual, spent)
	}
	if usual, _ := usualPurchases([]Entry{buy("2026-11-02", 600), buy("2026-12-01", 50)}, today); usual != 600 {
		t.Errorf("one month of ledger: %s", usual)
	}
	if usual, _ := usualPurchases([]Entry{buy("2026-12-01", 50)}, today); usual != 0 {
		t.Errorf("no finished month: %s", usual)
	}
}

func TestCheckBilling(t *testing.T) {
	today := on("2026-12-10")
	inv := shop(true,
		service("1", core.StatusSuspended, "2027-01-01", ""),
		service("2", core.StatusActive, "2026-11-20", ""),
		service("3", core.StatusActive, "2026-11-15", ""),
		service("4", core.StatusActive, "", "2026-10-15"),
		service("5", core.StatusActive, "2027-01-02", ""),
		service("6", core.StatusCancelled, "2026-10-01", ""),
		service("7", core.StatusActive, "2027-01-02", ""),
		service("8", core.StatusActive, "2027-01-02", "2026-12-01"), // just sold
		service("9", core.StatusActive, "2027-02-02", ""),           // two periods at once
		service("10", core.StatusSuspended, "2026-12-01", ""))       // really unpaid
	entries := []Entry{
		pay(1, "2026-09-01", 1000, "cx:main:1"), pay(2, "2026-12-01", 1000, "cx:main:1"),
		pay(3, "2026-10-20", 1000, "cx:main:2"), pay(4, "2026-10-15", 1000, "cx:main:3"),
		pay(5, "2026-12-01", 1000, "cx:main:5"), pay(6, "2026-12-02", 1000, "cx:main:5"),
		pay(7, "2026-09-01", 1000, "cx:main:6"), pay(8, "2026-12-02", 600, "cx:main:7"),
		pay(9, "2026-11-02", 1000, "cx:main:9"), pay(10, "2026-12-02", 1000, "cx:main:9"), pay(11, "2026-12-02", 1000, "cx:main:9"),
		pay(12, "2026-11-01", 1000, "cx:main:10"),
	}
	open := func(id, service, due string) OpenInvoice {
		return OpenInvoice{Source: "cx:main", ExternalID: id, Party: "Alice", Reference: id, Amount: 1000, Due: on(due), Services: []string{"cx:main:" + service}}
	}
	recv := []Receivables{{Source: "main", ReadAt: today.Time, Invoices: []OpenInvoice{open("A", "3", "2026-11-15"), open("B", "6", "2026-10-01"), open("C", "7", "2027-01-02"), open("D", "7", "2027-01-02"), open("E", "10", "2026-12-01")}}}
	s := plain()
	check := func(inv *core.Inventory, recv []Receivables) (string, CheckReport) {
		r := CheckBilling(inv, Subscriptions(inv, entries, s, today, time.UTC), entries, recv, s, today, time.UTC)
		out := ""
		for _, m := range r.Found {
			out += m.Code + ":" + m.Name + " "
		}
		return out, r
	}
	got, rep := check(inv, recv)
	if want := "F01:s1 F02:s2 F05:s5 F03:s3 F04:s4 F06:s7 F07:s6 F08:s7 "; got != want || len(rep.Unread) != 0 {
		t.Errorf("found %s\nwant  %s", got, want)
	}
	for _, m := range rep.Found {
		if m.Code == CheckPrice && (m.Amount != 600 || m.Expected != 1000 || m.Offer != "Mini") {
			t.Errorf("price: %+v", m)
		}
	}

	// A billing system may only give the name of who paid.
	named := append(slices.Clone(entries), Entry{Seq: 20, Kind: Receipt, Date: on("2026-10-15"), Amount: 1000, Party: "Alice", Method: "card", Reference: "dépôt", Source: "cx:main", ExternalID: "dep"})
	for _, m := range CheckBilling(inv, Subscriptions(inv, named, s, today, time.UTC), named, recv, s, today, time.UTC).Found {
		if m.Code == CheckNeverPaid {
			t.Errorf("deposit under a name: %+v", m)
		}
	}

	// Without the unpaid invoices, nothing is said about them.
	recv[0].Error = "timeout"
	if got, rep := check(inv, recv); got != "F01:s1 F05:s5 F08:s7 " || len(rep.Unread) != 1 {
		t.Errorf("invoices unread: %s %v", got, rep.Unread)
	}
	inv.Sources[0].OK = false
	if got, rep := check(inv, recv); got != "" || len(rep.Unread) != 1 {
		t.Errorf("services unread: %s %v", got, rep.Unread)
	}
}
