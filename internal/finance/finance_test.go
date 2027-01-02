package finance

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

func day(s string) Date {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return Date{t}
}

func eur(s string) Cents {
	c, err := ParseEUR(s)
	if err != nil {
		panic(err)
	}
	return c
}

func TestMoney(t *testing.T) {
	cases := map[string]Cents{"12": 1200, "12,5": 1250, "1 234,56": 123456, "-3.10": -310, "0,07 €": 7}
	for in, want := range cases {
		if got, err := ParseEUR(in); err != nil || got != want {
			t.Errorf("ParseEUR(%q) = %d, %v", in, got, err)
		}
	}
	if _, err := ParseEUR("1,234"); err == nil {
		t.Error("3 decimals must fail")
	}
	if s := Cents(123456).String(); s != "1 234,56 €" {
		t.Errorf("String = %q", s)
	}
	if got := Cents(1000).MulPct(21.2); got != 212 {
		t.Errorf("MulPct = %d", got)
	}
	if got := Cents(333).MulPct(21.2); got != 71 { // 70.596 -> 71
		t.Errorf("MulPct rounding = %d", got)
	}
}

func settings() *Settings {
	return &Settings{
		Regime: "micro", Activity: "bic_services", CreationDate: day("2024-03-15"),
		Nodes: []NodeCost{
			{Name: "eu1", Rent: eur("60"), License: eur("15"), Panel: "pterodactyl"},
			{Name: "web1", Rent: eur("30"), License: eur("12,50"), Panel: "plesk", Since: day("2026-02-01")},
		},
		Recurring:       []Recurring{{Name: "Domaines", Category: "domaines", Monthly: eur("5")}},
		Offers:          []Offer{{Name: "MC 4Go", Price: eur("8"), Node: "eu1", Products: []string{"clientxcms:main:3"}}},
		MicroCeiling:    eur("83600"),
		VATFranchise:    eur("37500"),
		VariableCostPct: 2,
	}
}

func TestRates(t *testing.T) {
	s := settings()
	if r := s.Rate(day("2026-05-01").Time); r != 21.2 {
		t.Errorf("rate = %v", r)
	}
	s.VersementLiberatoire = true
	if r := s.Rate(day("2026-05-01").Time); r != 22.9 {
		t.Errorf("rate VL = %v", r)
	}
	s.ACRE = &ACRE{Until: day("2026-06-30"), Rate: 10.6}
	if r := s.Rate(day("2026-06-30").Time); r != 10.6 {
		t.Errorf("rate ACRE = %v", r)
	}
	if r := s.Rate(day("2026-07-01").Time); r != 22.9 {
		t.Errorf("rate after ACRE = %v", r)
	}
}

func TestCFE(t *testing.T) {
	s := settings() // created 2024-03-15
	yearly := map[int]Cents{2024: eur("4000"), 2025: eur("12000"), 2026: eur("20000")}
	if a, _ := CFEAnnual(s, 2024, yearly); a != 0 {
		t.Errorf("creation year = %s", a)
	}
	// 2025: N-2 = 2023 < creation -> 2024 turnover brought to 12 months:
	// 4000 * 12 / 10 = 4800 <= 5000 -> exempt.
	if a, note := CFEAnnual(s, 2025, yearly); a != 0 || !strings.Contains(note, "exonéré") {
		t.Errorf("2025 = %s (%s)", a, note)
	}
	yearly[2024] = eur("6000") // 7200 over 12 months
	base := eur("500")
	s.CFE = CFE{MinimumBase: &base, CommuneRate: 25}
	// 2025 is the second year: base 250. 250*25% = 62.50 + 1.12% = 2.80 -> 65.30, +1% = 65.95
	if a, _ := CFEAnnual(s, 2025, yearly); a != eur("65,95") {
		t.Errorf("2025 = %s", a)
	}
	// 2026: N-2 = 2024 = 6000 > 5000, full base 500: 125 + 5.60 = 130.60, +1.31 = 131.91
	if a, _ := CFEAnnual(s, 2026, yearly); a != eur("131,91") {
		t.Errorf("2026 = %s", a)
	}
	last := eur("210")
	s.CFE.LastAmount = &last
	if a, _ := CFEAnnual(s, 2026, yearly); a != last {
		t.Errorf("last amount = %s", a)
	}
}

func TestLedgerChainAndCancel(t *testing.T) {
	store := &MemoryLedger{}
	now := time.Date(2026, 3, 1, 10, 0, 0, 123456789, time.UTC)
	l := &Ledger{Store: store, Now: func() time.Time { return now }, Actor: "keny"}
	ctx := context.Background()
	r := Entry{Kind: Receipt, Date: day("2026-02-03"), Amount: eur("8"), Party: "Alice", Method: "card", Reference: "FA-2026-001", Source: "clientxcms:main", ExternalID: "1"}
	e1, err := l.Append(ctx, r)
	if err != nil || e1.Seq != 1 || e1.PrevHash != "" {
		t.Fatalf("e1 = %+v, %v", e1, err)
	}
	if _, err := l.Append(ctx, r); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("re-import must be refused, got %v", err)
	}
	if _, err := l.Append(ctx, Entry{Kind: Receipt, Date: day("2026-02-03"), Amount: eur("8")}); err == nil {
		t.Fatal("receipt without client/method/reference must fail")
	}
	c, err := l.Cancel(ctx, 1, "doublon")
	if err != nil || c.Amount != -e1.Amount || c.Cancels != 1 || c.PrevHash != e1.Hash {
		t.Fatalf("cancel = %+v, %v", c, err)
	}
	if _, err := l.Cancel(ctx, 1, "again"); err == nil {
		t.Fatal("double cancel must fail")
	}
	all, _ := store.Entries(ctx, EntryFilter{})
	if err := Verify(all); err != nil {
		t.Fatal(err)
	}
	store.Tamper(1, func(e *Entry) { e.Amount = eur("80") })
	all, _ = store.Entries(ctx, EntryFilter{})
	if err := Verify(all); err == nil || !strings.Contains(err.Error(), "entry 1") {
		t.Fatalf("tampering not detected: %v", err)
	}
}

func TestReportMonthly(t *testing.T) {
	s := settings()
	entries := []Entry{
		{Seq: 1, Kind: Receipt, Date: day("2026-01-05"), Amount: eur("100"), Source: "clientxcms:main", Node: "eu1", Products: []string{"clientxcms:main:3"}},
		{Seq: 2, Kind: Receipt, Date: day("2026-02-05"), Amount: eur("300"), Source: "whmcs:old", Node: "web1"},
		{Seq: 3, Kind: Purchase, Date: day("2026-02-10"), Amount: eur("20"), Category: "matériel"},
		{Seq: 4, Kind: Receipt, Date: day("2026-02-11"), Amount: eur("-100"), Source: "clientxcms:main", Cancels: 1},
	}
	rep := BuildReport(entries, s, Filter{From: day("2026-01-01").Time, To: day("2026-02-01").Time})
	if len(rep.Rows) != 2 {
		t.Fatalf("rows = %d", len(rep.Rows))
	}
	jan, feb := rep.Rows[0], rep.Rows[1]
	// January: 100 turnover, 21.20 contributions, 2.00 variable, nodes eu1 75 (web1 starts in Feb), recurring 5.
	// CFE 2026: N-2 = 2024 has no receipts -> exempt.
	if jan.Turnover != eur("100") || jan.Contributions != eur("21,20") || jan.NodeCosts != eur("75") ||
		jan.Recurring != eur("5") || jan.CFE != 0 || jan.Result != eur("-3,20") {
		t.Errorf("jan = %+v", jan)
	}
	// Break-even = 80 / (1 - 0.212 - 0.02) = 104.17
	if jan.BreakEven != eur("104,17") {
		t.Errorf("jan break-even = %s", jan.BreakEven)
	}
	// February: 300 - 100 (cancellation) = 200; nodes 75 + 42.50; purchases 20.
	if feb.Turnover != eur("200") || feb.NodeCosts != eur("117,50") || feb.Purchases != eur("20") || feb.Receipts != 1 {
		t.Errorf("feb = %+v", feb)
	}
	if rep.Total.Cumulative != jan.Result+feb.Result {
		t.Errorf("cumulative = %s", rep.Total.Cumulative)
	}

	// Node filter: only web1 revenue and costs, no general costs.
	web := BuildReport(entries, s, Filter{From: day("2026-02-01").Time, To: day("2026-02-01").Time, Node: "web1"})
	if r := web.Rows[0]; r.Turnover != eur("300") || r.NodeCosts != eur("42,50") || r.Recurring != 0 || r.Purchases != 0 {
		t.Errorf("node filter = %+v", r)
	}
	// Offer filter: products of "MC 4Go".
	off := BuildReport(entries, s, Filter{From: day("2026-01-01").Time, To: day("2026-01-01").Time, Offer: "MC 4Go"})
	if off.Rows[0].Turnover != eur("100") {
		t.Errorf("offer filter = %+v", off.Rows[0])
	}
}

func TestThresholdAlerts(t *testing.T) {
	s := settings()
	entries := []Entry{{Seq: 1, Kind: Receipt, Date: day("2026-06-01"), Amount: eur("31000")}}
	rep := BuildReport(entries, s, Filter{From: day("2026-06-01").Time, To: day("2026-06-01").Time})
	if len(rep.Alerts) != 1 || !strings.Contains(rep.Alerts[0], "TVA") {
		t.Fatalf("alerts = %v", rep.Alerts)
	}
}

type fakeSource struct{ pays []Payment }

func (f fakeSource) Name() string { return "clientxcms:main" }
func (f fakeSource) Payments(context.Context, time.Time) ([]Payment, error) {
	return f.pays, nil
}

func TestSyncIdempotentAndPlaced(t *testing.T) {
	paris, _ := time.LoadLocation("Europe/Paris")
	s := settings()
	s.Nodes[0].Inventory = "pterodactyl:eu:1"
	inv := &core.Inventory{
		Services: []core.Service{{Ref: core.SourceRef{System: "clientxcms", Instance: "main", ID: "1234"}, Product: "3"}},
		Servers:  []core.Server{{Ref: core.SourceRef{System: "pterodactyl", Instance: "eu", ID: "5"}, NodeID: "1"}},
		Links: []core.Link{{Service: core.SourceRef{System: "clientxcms", Instance: "main", ID: "1234"},
			Server: core.SourceRef{System: "pterodactyl", Instance: "eu", ID: "5"}, Method: core.LinkExternalID}},
	}
	src := fakeSource{pays: []Payment{
		// 00:30 in Paris on Feb 1st is still Jan 31st in UTC: the book must say Feb 1st.
		{Source: "clientxcms:main", ExternalID: "2", Date: time.Date(2026, 1, 31, 23, 30, 0, 0, time.UTC), Amount: eur("8"), Party: "Alice", Method: "card", Reference: "FA-2", Services: []string{"clientxcms:main:1234"}},
		{Source: "clientxcms:main", ExternalID: "1", Date: time.Date(2026, 1, 10, 9, 0, 0, 0, time.UTC), Amount: eur("8"), Party: "Alice", Method: "card", Reference: "FA-1"},
	}}
	store := &MemoryLedger{}
	l := &Ledger{Store: store, Now: time.Now, Actor: "sync"}
	res := Sync(context.Background(), l, []PaymentSource{src}, inv, s, time.Time{}, paris)
	if res[0].Added != 2 || res[0].Unplaced != 1 || res[0].Err != nil {
		t.Fatalf("first sync = %+v", res[0])
	}
	all, _ := store.Entries(context.Background(), EntryFilter{})
	if all[0].Reference != "FA-1" || all[1].Date.Format("2006-01-02") != "2026-02-01" || all[1].Node != "eu1" || all[1].Products[0] != "clientxcms:main:3" {
		t.Fatalf("entries = %+v", all)
	}
	res = Sync(context.Background(), l, []PaymentSource{src}, inv, s, time.Time{}, paris)
	if res[0].Added != 0 || res[0].Skipped != 2 {
		t.Fatalf("second sync = %+v", res[0])
	}
}

// An import made while the panel is down still finds the machine, and an
// invoice in dollars is not written as euros.
func TestSyncWhilePanelDownAndForeignCurrency(t *testing.T) {
	s := settings()
	s.Nodes[0].Inventory = "pterodactyl:eu:1"
	svc, srv := core.SourceRef{System: "clientxcms", Instance: "main", ID: "1"}, core.SourceRef{System: "pterodactyl", Instance: "eu", ID: "5"}
	inv := &core.Inventory{Services: []core.Service{{Ref: svc}}, Kept: &core.Kept{Servers: []core.Server{{Ref: srv, NodeID: "1"}},
		Links: []core.Link{{Service: svc, Server: srv, Method: core.LinkExternalID}}}}
	day := time.Date(2026, 1, 10, 9, 0, 0, 0, time.UTC)
	src := fakeSource{pays: []Payment{
		{Source: "clientxcms:main", ExternalID: "1", Date: day, Amount: 800, Currency: "eur", Party: "A", Method: "card", Reference: "1", Services: []string{svc.String()}},
		{Source: "clientxcms:main", ExternalID: "2", Date: day, Amount: 800, Currency: "USD", Party: "B", Method: "card", Reference: "2"},
	}}
	store := &MemoryLedger{}
	res := Sync(context.Background(), &Ledger{Store: store, Now: time.Now, Actor: "sync"}, []PaymentSource{src}, inv, s, time.Time{}, time.UTC)[0]
	all, _ := store.Entries(context.Background(), EntryFilter{})
	if res.Added != 1 || res.Foreign != 1 || res.Err != nil || len(all) != 1 || all[0].Node != "eu1" {
		t.Fatalf("%+v, %+v", res, all)
	}
	owed := []Receivables{{Source: "main", Invoices: []OpenInvoice{{Source: "clientxcms:main", ExternalID: "3", Amount: 100, Currency: "USD", Party: "B"}}}}
	if d, i, o := BuildDebtors(owed, nil, nil, Date{day}), BuildInvoices(nil, owed, Date{day}), openInvoices(owed, nil); len(d)+len(i)+len(o) != 0 {
		t.Errorf("dollars counted as euros: %v %v %v", d, i, o)
	}
}

// The money of an invoice paid with the customer's credit came in with the
// deposit. Receipts written by an older Cairn can still be given back.
func TestSyncPaidWithCredit(t *testing.T) {
	day := time.Date(2026, 1, 10, 9, 0, 0, 0, time.UTC)
	pay := func(id string, amount Cents, credit bool) Payment {
		return Payment{Source: "clientxcms:main", ExternalID: id, Date: day, Amount: amount, Party: "A", Method: "balance", Reference: id, Credit: credit}
	}
	store := &MemoryLedger{}
	l := &Ledger{Store: store, Now: time.Now, Actor: "sync"}
	run := func(pays ...Payment) SyncResult {
		return Sync(context.Background(), l, []PaymentSource{fakeSource{pays: pays}}, nil, settings(), time.Time{}, time.UTC)[0]
	}
	if r := run(pay("deposit", 5000, false), pay("1", 800, true), pay("2", 900, true), pay("2-refund", -900, true)); r.Added != 1 || r.Credit != 3 || r.Err != nil {
		t.Fatalf("%+v", r)
	}
	run(pay("3", 700, false)) // as an older version did
	if r := run(pay("3", 700, true), pay("3-refund", -700, true)); r.Added != 1 || r.Skipped != 1 || r.Credit != 0 || r.Err != nil {
		t.Fatalf("%+v", r)
	}
	all, _ := store.Entries(context.Background(), EntryFilter{})
	if len(all) != 3 || all[2].Amount != -700 || all[2].Refunds != all[1].Seq {
		t.Errorf("%+v", all)
	}
}

func TestExampleSettingsLoad(t *testing.T) {
	s, err := LoadSettings("../../finance.example.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Nodes) != 3 || s.Nodes[1].Monthly() != eur("43,49") {
		t.Fatalf("nodes = %+v", s.Nodes)
	}
}
