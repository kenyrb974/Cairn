package finance

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

func refundBook(t *testing.T) (*Ledger, *MemoryLedger) {
	t.Helper()
	st := &MemoryLedger{}
	l := &Ledger{Store: st, Now: time.Now, Actor: "test"}
	if _, err := l.Append(context.Background(), Entry{Kind: Receipt, Date: day("2026-03-02"), Amount: 1000, Party: "Alice Martin <a@example.com>", Method: "card",
		Reference: "F-12", Source: "clientxcms:main", ExternalID: "12", Node: "eu1", Services: []string{"clientxcms:main:5"}}); err != nil {
		t.Fatal(err)
	}
	return l, st
}

func TestRefund(t *testing.T) {
	ctx := context.Background()
	l, st := refundBook(t)
	e, err := l.Refund(ctx, 1, Refund{Amount: 150, Date: day("2026-03-05"), Note: "panne"})
	if err != nil {
		t.Fatal(err)
	}
	if e.Amount != -150 || e.Refunds != 1 || e.Node != "eu1" || e.Method != "card" || e.Reference != "Remboursement F-12" || e.ExternalID != "" || len(e.Services) != 1 {
		t.Errorf("entry: %+v", e)
	}
	on5 := day("2026-03-05")
	for name, c := range map[string]struct {
		seq int64
		r   Refund
		err error
	}{
		"sent twice":     {1, Refund{Amount: 150, Date: on5}, ErrRefundStale},
		"too big":        {1, Refund{Amount: 851, Date: on5, Known: 1}, ErrRefundTooBig},
		"before payment": {1, Refund{Amount: 1, Date: day("2026-03-01"), Known: 1}, ErrRefundTooEarly},
		"of a refund":    {2, Refund{Amount: 1, Date: on5}, ErrNotRefundable},
		"unknown":        {9, Refund{Amount: 1, Date: on5}, ErrNotFound},
	} {
		if _, err := l.Refund(ctx, c.seq, c.r); !errors.Is(err, c.err) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := l.Cancel(ctx, 1, "x"); !errors.Is(err, ErrHasRefunds) {
		t.Errorf("cancel a refunded receipt: %v", err)
	}
	if _, err := l.Cancel(ctx, 2, "wrong amount"); err != nil {
		t.Fatal(err)
	}
	all, _ := st.Entries(ctx, EntryFilter{})
	if r := RefundsBySeq(all)[1]; r != (Refunds{}) {
		t.Errorf("a cancelled refund still counts: %+v", r)
	}
	if _, err := l.Refund(ctx, 1, Refund{Amount: 1000, Date: on5}); err != nil {
		t.Errorf("full refund after the cancellation: %v", err)
	}
	all, _ = st.Entries(ctx, EntryFilter{})
	if err := Verify(all); err != nil || len(all) != 4 {
		t.Errorf("chain: %v, %d entries", err, len(all))
	}
}

type refundSource []Payment

func (refundSource) Name() string { return "main" }
func (s refundSource) Payments(context.Context, time.Time) ([]Payment, error) {
	return s, nil
}

// The billing system ends up refunding in full an invoice already refunded
// in part: only the rest leaves the book.
func TestSyncAfterPartialRefund(t *testing.T) {
	ctx := context.Background()
	full := Payment{Source: "clientxcms:main", ExternalID: "12-refund", Date: day("2026-03-09").Time, Amount: -1000, Party: "Alice", Method: "card", Reference: "R"}
	for _, c := range []struct{ given, left Cents }{{0, -1000}, {150, -850}, {1000, 0}} {
		l, st := refundBook(t)
		if c.given > 0 {
			if _, err := l.Refund(ctx, 1, Refund{Amount: c.given, Date: day("2026-03-05")}); err != nil {
				t.Fatal(err)
			}
		}
		for range 2 { // the second reading adds nothing
			if res := Sync(ctx, l, []PaymentSource{refundSource{full}}, nil, &Settings{}, time.Time{}, time.UTC); res[0].Err != nil {
				t.Fatal(res[0].Err)
			}
		}
		all, _ := st.Entries(ctx, EntryFilter{})
		var sum Cents
		for _, e := range all {
			sum += e.Amount
		}
		last := all[len(all)-1]
		if sum != 0 || c.left != 0 && (last.Amount != c.left || last.Refunds != 1) {
			t.Errorf("given %d: the book totals %d, last %+v", c.given, sum, last)
		}
	}
}

func TestBankProposesRefund(t *testing.T) {
	ctx := context.Background()
	l, st := refundBook(t)
	tx := func(key string, amount Cents, party string) BankTx {
		return BankTx{Key: key, Account: "Shine", Date: day("2026-03-06"), Amount: amount, Party: party}
	}
	txs := []BankTx{tx("part", -150, "VIR ALICE MARTIN"), tx("big", -1001, "ALICE MARTIN"), tx("else", -150, "OVH"), tx("in", 150, "ALICE MARTIN")}
	propose := func() map[string]bool {
		all, _ := st.Entries(ctx, EntryFilter{})
		got := map[string]bool{}
		for _, x := range MatchBank(txs, all, nil, nil) {
			got[x.Key] = x.Refund != nil && x.Refund.Seq == 1
		}
		return got
	}
	if got := propose(); !got["part"] || got["big"] || got["else"] || got["in"] {
		t.Errorf("proposed: %v", got)
	}
	if _, err := l.Refund(ctx, 1, Refund{Amount: 150, Date: day("2026-03-06"), Bank: "part"}); err != nil {
		t.Fatal(err)
	}
	if got := propose(); got["part"] {
		t.Error("the line has its entry")
	}
}

func TestBuildInvoices(t *testing.T) {
	ctx := context.Background()
	l, st := refundBook(t)
	l.Append(ctx, Entry{Kind: Receipt, Date: day("2026-03-03"), Amount: 500, Party: "Bob", Method: "cash", Reference: "x", Source: "manual"})
	l.Refund(ctx, 1, Refund{Amount: 150, Date: day("2026-03-05")})
	recv := []Receivables{{Source: "main", Invoices: []OpenInvoice{
		{Source: "clientxcms:main", ExternalID: "12", Amount: 1000, Reference: "already paid"},
		{Source: "clientxcms:main", ExternalID: "13", Amount: 300, Reference: "soon", Due: day("2026-03-20")},
		{Source: "clientxcms:main", ExternalID: "14", Amount: 700, Reference: "late", Due: day("2026-03-01")},
	}}}
	all, _ := st.Entries(ctx, EntryFilter{})
	today := day("2026-03-10")
	list := BuildInvoices(all, recv, today)
	var got []string
	for _, i := range list {
		got = append(got, i.Reference+" "+string(i.State))
	}
	if s := strings.Join(got, ", "); s != "late late, soon open, F-12 part_refunded" {
		t.Fatalf("invoices: %s", s)
	}
	if list[0].DaysLate != 9 || list[2].Refunded != 150 {
		t.Errorf("%+v", list)
	}
	if n := TotalInvoices(list, all, today); n.Owed != 1000 || n.Late != 700 || n.PaidMonth != 1000 || n.RefundedYear != 150 {
		t.Errorf("totals: %+v", n)
	}
}

// busyLedger has someone else write one entry during the import.
type busyLedger struct {
	*MemoryLedger
	other  func()
	after  int // inserts
	asked  int // times the last entry was read
	wrote  int
	racing bool
}

func (b *busyLedger) LastEntry(ctx context.Context) (*Entry, error) {
	if !b.racing {
		b.asked++
	}
	return b.MemoryLedger.LastEntry(ctx)
}

func (b *busyLedger) InsertEntry(ctx context.Context, e Entry) error {
	if b.wrote++; b.wrote == b.after {
		b.racing = true
		b.other()
		b.racing = false
	}
	return b.MemoryLedger.InsertEntry(ctx, e)
}

// A long import reads the end of the book once, stays chained when someone
// writes meanwhile, and finds the receipt of a refund written just before.
func TestSyncManyWithRefunds(t *testing.T) {
	ctx := context.Background()
	st := &busyLedger{MemoryLedger: &MemoryLedger{}, after: 300}
	l := &Ledger{Store: st, Now: time.Now, Actor: "test"}
	st.other = func() {
		if _, err := (&Ledger{Store: st.MemoryLedger, Now: time.Now, Actor: "else"}).Append(ctx, Entry{Kind: Purchase, Date: day("2026-03-02"), Amount: 5, Party: "OVH", Method: "card", Reference: "A"}); err != nil {
			t.Fatal(err)
		}
	}
	var pays []Payment
	for i := range 400 {
		p := Payment{Source: "clientxcms:main", ExternalID: strconv.Itoa(i), Date: day("2026-03-02").Time, Amount: 1000, Party: "Alice", Method: "card", Reference: "F"}
		pays = append(pays, p)
		if i%4 == 0 {
			p.ExternalID, p.Amount = p.ExternalID+"-refund", -1000
			pays = append(pays, p)
		}
	}
	res := Sync(ctx, l, []PaymentSource{refundSource(pays)}, nil, &Settings{}, time.Time{}, time.UTC)
	if res[0].Err != nil || res[0].Added != 500 {
		t.Fatalf("%+v", res[0])
	}
	all, _ := st.Entries(ctx, EntryFilter{})
	if err := Verify(all); err != nil || len(all) != 501 {
		t.Errorf("chain: %v, %d entries", err, len(all))
	}
	given := RefundsBySeq(all)
	for _, e := range all {
		if e.Amount < 0 && e.Refunds == 0 {
			t.Errorf("a refund without its receipt: %+v", e)
		}
	}
	if len(given) != 100 {
		t.Errorf("%d receipts given back", len(given))
	}
	if st.asked > 4 {
		t.Errorf("the last entry was read %d times", st.asked)
	}
}
