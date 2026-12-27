package finance

import (
	"context"
	"errors"
	"testing"
	"time"
)

func on(v string) Date {
	d, err := time.Parse("2006-01-02", v)
	if err != nil {
		panic(err)
	}
	return Date{d}
}

func duesConfig(created, freq, since string) *Settings {
	return &Settings{Regime: "micro", Activity: "bic_services", CreationDate: on(created), Dues: &DuesSettings{Contributions: freq, Since: on(since), Method: "card"}}
}

func keysOf(dues []Due) map[string]string {
	m := map[string]string{}
	for _, d := range dues {
		m[d.Key] = d.Date.Format("2006-01-02")
	}
	return m
}

func TestURSSAFDeadlines(t *testing.T) {
	for name, c := range map[string]struct {
		s     *Settings
		today string
		want  map[string]string
	}{
		"quarterly": {duesConfig("2024-01-01", Quarterly, "2026-07-01"), "2026-12-24",
			map[string]string{"urssaf@2026-09": "2026-10-31", "urssaf@2026-12": "2027-01-31"}},
		// Examples of justice.fr for a new business.
		"first quarters": {duesConfig("2026-04-12", Quarterly, "2026-01-01"), "2026-10-05",
			map[string]string{"urssaf@2026-09": "2026-10-31", "urssaf@2026-12": "2027-01-31"}},
		"first months": {duesConfig("2026-03-06", Monthly, "2026-01-01"), "2026-07-10",
			map[string]string{"urssaf@2026-06": "2026-07-31", "urssaf@2026-07": "2026-08-31"}},
		"february": {duesConfig("2024-01-01", Monthly, "2027-01-01"), "2027-01-10",
			map[string]string{"urssaf@2027-01": "2027-02-28"}},
	} {
		got := keysOf(BuildDues(nil, nil, c.s, nil, on(c.today)))
		if len(got) != len(c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
			continue
		}
		for k, v := range c.want {
			if got[k] != v {
				t.Errorf("%s: %s on %q, want %s", name, k, got[k], v)
			}
		}
	}
}

func TestURSSAFAmountAndPayment(t *testing.T) {
	ctx := context.Background()
	st := &MemoryLedger{}
	l := &Ledger{Store: st, Now: time.Now, Actor: "t"}
	for _, e := range []Entry{
		{Date: on("2026-06-30"), Amount: 999900}, // earlier quarter
		{Date: on("2026-07-01"), Amount: 100000}, {Date: on("2026-09-30"), Amount: 50000}, {Date: on("2026-09-30"), Amount: -10000},
	} {
		e.Kind, e.Party, e.Method, e.Reference = Receipt, "A", "card", "F"
		if _, err := l.Append(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	s := duesConfig("2024-01-01", Quarterly, "2026-07-01")
	today := on("2026-11-02")
	find := func() Due {
		all, _ := st.Entries(ctx, EntryFilter{})
		for _, d := range BuildDues(nil, nil, s, all, today) {
			if d.Key == "urssaf@2026-09" {
				return d
			}
		}
		t.Fatal("quarter missing")
		return Due{}
	}
	d := find()
	if d.Amount != 29680 || !d.Estimated || !d.Late() || d.Days != -2 || d.Method != "card" { // 1400 € × 21.2 %
		t.Fatalf("due = %+v", d)
	}
	// URSSAF asked for 296 €: less than the estimate, but settled.
	pay := DuePayment{Date: on("2026-11-02"), Amount: 29600, Method: "card", Account: "Shine", Settles: true, Seen: d.Entries}
	e, err := l.PayDue(ctx, d, pay)
	if err != nil {
		t.Fatal(err)
	}
	if d := find(); d.State != DuePaid || d.Account != "Shine" || !d.PaidOn.Equal(today.Time) {
		t.Errorf("after payment: %+v", d)
	}
	if _, err := l.PayDue(ctx, d, pay); !errors.Is(err, ErrDuplicate) {
		t.Errorf("same form twice: %v", err)
	}
	// The report already counts contributions as an estimate.
	all, _ := st.Entries(ctx, EntryFilter{})
	row := BuildReport(all, s, Filter{From: on("2026-11-01").Time, To: on("2026-11-01").Time}).Rows[0]
	if row.Purchases != 0 || row.Result != 0 {
		t.Errorf("a levy changed the result: %+v", row)
	}
	// Cancelling the entry reopens the deadline, and it can be paid again.
	if _, err := l.Cancel(ctx, e.Seq, "wrong"); err != nil {
		t.Fatal(err)
	}
	d = find()
	if d.State != DueOpen || d.Remaining != 29680 || d.Entries != 2 {
		t.Fatalf("after cancellation: %+v", d)
	}
	pay.Seen = d.Entries
	if _, err := l.PayDue(ctx, d, pay); err != nil {
		t.Errorf("paying again: %v", err)
	}
	all, _ = st.Entries(ctx, EntryFilter{})
	if err := Verify(all); err != nil {
		t.Error(err)
	}
}

func TestRepeatingBill(t *testing.T) {
	b := Bill{ID: "a", Kind: Purchase, Party: "OVH", Amount: 5000, Due: on("2026-01-31"), Repeat: Monthly}
	got := keysOf(BuildDues([]Bill{b}, nil, nil, nil, on("2026-03-15")))
	want := map[string]string{"a@2026-01-31": "2026-01-31", "a@2026-02-28": "2026-02-28", "a@2026-03-31": "2026-03-31", "a@2026-04-30": "2026-04-30"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for k := range want {
		if got[k] == "" {
			t.Errorf("missing %s in %v", k, got)
		}
	}
	// A yearly bill always shows its next deadline, however far.
	b.Repeat = Yearly
	if got := keysOf(BuildDues([]Bill{b}, nil, nil, nil, on("2026-03-15"))); len(got) != 2 || got["a@2027-01-31"] == "" {
		t.Errorf("yearly: %v", got)
	}
	// Stopped: what was due before stays.
	stop := on("2026-02-10")
	b.Repeat, b.ClosedOn = Monthly, &stop
	if got := keysOf(BuildDues([]Bill{b}, nil, nil, nil, on("2026-03-15"))); len(got) != 1 || got["a@2026-01-31"] == "" {
		t.Errorf("stopped: %v", got)
	}
}

func TestPartialSkippedAndClosed(t *testing.T) {
	one := Bill{ID: "x", Kind: Purchase, Party: "P", Amount: 10000, Due: on("2026-03-01")}
	pay := func(seq int64, amount Cents) Entry {
		return Entry{Seq: seq, Kind: Purchase, Bill: "x", Amount: amount, Date: on("2026-03-02"), Method: "card"}
	}
	today := on("2026-03-10")
	d := BuildDues([]Bill{one}, nil, nil, []Entry{pay(1, 4000)}, today)[0]
	if d.State != DuePartial || d.Remaining != 6000 || d.Days != -9 {
		t.Errorf("partial: %+v", d)
	}
	if d := BuildDues([]Bill{one}, nil, nil, []Entry{pay(1, 4000), pay(2, 6000)}, today)[0]; d.State != DuePaid {
		t.Errorf("two halves: %+v", d)
	}
	if d := BuildDues([]Bill{one}, []Skip{{Key: "x", Reason: "r"}}, nil, nil, today)[0]; d.State != DueSkipped || d.Late() {
		t.Errorf("skipped: %+v", d)
	}
	one.ClosedOn = &today
	if got := BuildDues([]Bill{one}, nil, nil, nil, today); len(got) != 0 {
		t.Errorf("closed: %+v", got)
	}
}

func TestCFEDeadline(t *testing.T) {
	s := duesConfig("2023-01-01", "", "2026-01-01")
	s.Dues.CFE = true
	big := []Entry{{Kind: Receipt, Date: on("2024-05-01"), Amount: 2000000}}
	d := BuildDues(nil, nil, s, big, on("2026-12-01"))
	if len(d) != 1 || d[0].Key != "cfe@2026" || !d[0].Unknown || d[0].Date.Format("2006-01-02") != "2026-12-15" {
		t.Fatalf("unknown amount: %+v", d)
	}
	last := Cents(23000)
	s.CFE.LastAmount = &last
	if d := BuildDues(nil, nil, s, big, on("2026-12-01")); len(d) != 1 || d[0].Amount != 23000 || d[0].Unknown {
		t.Errorf("last notice: %+v", d)
	}
	if d := BuildDues(nil, nil, s, nil, on("2026-12-01")); len(d) != 0 {
		t.Errorf("exempt under 5 000 €: %+v", d)
	}
}

// A charge of finance.json paid through a bill is counted once.
func TestPlannedChargeCountedOnce(t *testing.T) {
	s := duesConfig("2024-01-01", "", "2026-01-01")
	s.Recurring = []Recurring{{Name: "Banque", Category: "banque", Monthly: 900}}
	f := Filter{From: on("2026-03-01").Time, To: on("2026-03-01").Time}
	e := Entry{Seq: 1, Kind: Purchase, Date: on("2026-03-02"), Amount: 900, Planned: "Banque"}
	if r := BuildReport([]Entry{e}, s, f).Rows[0]; r.Result != -900 {
		t.Errorf("result = %s", r.Result)
	}
	e.Planned = ""
	if r := BuildReport([]Entry{e}, s, f).Rows[0]; r.Result != -1800 {
		t.Errorf("unplanned: result = %s", r.Result)
	}
}

func TestDebtors(t *testing.T) {
	recv := []Receivables{{Source: "x:y", Invoices: []OpenInvoice{
		{Source: "x:y", ExternalID: "1", Party: "Alice", Amount: 800, Due: on("2026-03-01")},
		{Source: "x:y", ExternalID: "2", Party: "Alice", Amount: 500, Due: on("2026-04-01")},
		{Source: "x:y", ExternalID: "3", Party: "Bob", Amount: 900, Due: on("2026-02-01")}, // paid since
		{Source: "x:y", ExternalID: "4", Party: "Chloé", Amount: 700},                      // no deadline
	}}}
	entries := []Entry{
		{Seq: 1, Kind: Receipt, Source: "x:y", ExternalID: "3", Party: "Bob", Amount: 900, Date: on("2026-03-05"), Method: "card"},
		{Seq: 2, Kind: Receipt, Source: "x:y", ExternalID: "0", Party: "Alice", Amount: 800, Date: on("2026-02-01"), Method: "paypal"},
	}
	today := on("2026-03-11")
	dues := BuildDues([]Bill{{ID: "q", Kind: Receipt, Party: "Mairie", Amount: 20000, Due: on("2026-03-10")}}, nil, nil, entries, today)
	got := BuildDebtors(recv, dues, entries, today)
	if len(got) != 3 || got[0].Party != "Alice" || got[1].Party != "Mairie" || got[2].Party != "Chloé" {
		t.Fatalf("debtors = %+v", got)
	}
	if a := got[0]; a.Late != 800 || a.Total != 1300 || a.DaysLate != 10 || a.LastMethod != "paypal" || len(a.Debts) != 2 {
		t.Errorf("Alice = %+v", a)
	}
	if got[1].DaysLate != 1 || got[1].Debts[0].DueKey != "q" || got[2].Late != 0 {
		t.Errorf("others = %+v", got[1:])
	}
}

func TestByMethodIgnoresCancelled(t *testing.T) {
	got := ByMethod([]Entry{
		{Seq: 1, Kind: Receipt, Method: "card", Amount: 1000}, {Seq: 2, Kind: Receipt, Method: "card", Amount: 500}, {Seq: 3, Kind: Receipt, Method: "card", Amount: -500, Cancels: 2},
		{Seq: 4, Kind: Levy, Method: "card", Account: "Shine", Amount: 300}, {Seq: 5, Kind: Purchase, Method: "card", Account: "Shine", Amount: 200},
	})
	if len(got) != 2 || got[0].In != 1000 || got[0].InCount != 1 || got[1].Out != 500 || got[1].OutCount != 2 || got[1].Account != "Shine" {
		t.Errorf("by method = %+v", got)
	}
}

type unpaidFake struct{ fail bool }

func (unpaidFake) Name() string                                           { return "x:y" }
func (unpaidFake) Payments(context.Context, time.Time) ([]Payment, error) { return nil, nil }
func (u unpaidFake) Unpaid(context.Context, *time.Location) ([]OpenInvoice, error) {
	if u.fail {
		return nil, errors.New("down")
	}
	return []OpenInvoice{{Source: "x:y", ExternalID: "1", Amount: 100}}, nil
}

func TestFailedReadingKeepsTheInvoices(t *testing.T) {
	ctx, st := context.Background(), &MemoryBills{}
	SyncUnpaid(ctx, st, []PaymentSource{unpaidFake{}}, on("2026-03-01").Time, time.UTC)
	errs := SyncUnpaid(ctx, st, []PaymentSource{unpaidFake{fail: true}}, on("2026-03-02").Time, time.UTC)
	got, _ := st.Receivables(ctx)
	if errs["x:y"] == nil || len(got) != 1 || len(got[0].Invoices) != 1 || got[0].Error != "down" || got[0].ReadAt.Day() != 1 {
		t.Errorf("after a failure: %+v, %v", got, errs)
	}
}

func TestForgetGone(t *testing.T) {
	ctx, st := context.Background(), &MemoryBills{}
	for _, src := range []string{"x:y", "gone"} {
		if err := st.SaveReceivables(ctx, Receivables{Source: src, Invoices: []OpenInvoice{{ExternalID: "1", Amount: 100}}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := ForgetGone(ctx, st, []PaymentSource{unpaidFake{fail: true}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Receivables(ctx); len(got) != 1 || got[0].Source != "x:y" {
		t.Errorf("%+v", got)
	}
}
