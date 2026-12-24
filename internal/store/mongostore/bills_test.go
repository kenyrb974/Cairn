package mongostore

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/finance"
)

// testBills runs inside TestMongoStore: dates, optional fields and
// replacements must survive the round trip.
func testBills(t *testing.T, ctx context.Context, s *Store) {
	t.Helper()
	day := func(v string) finance.Date {
		d, err := time.Parse("2006-01-02", v)
		if err != nil {
			t.Fatal(err)
		}
		return finance.Date{Time: d}
	}
	b := finance.Bill{ID: "ab12", Kind: finance.Purchase, Party: "OVH", Amount: 6499, Due: day("2026-01-31"), Repeat: finance.Monthly, CreatedAt: time.Now().UTC(), CreatedBy: "t"}
	if err := s.InsertBill(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := s.InsertBill(ctx, b); err == nil {
		t.Error("same bill id accepted twice")
	}
	bills, err := s.Bills(ctx)
	if err != nil || len(bills) != 1 || !bills[0].Due.Equal(b.Due.Time) || bills[0].Amount != 6499 || bills[0].ClosedOn != nil {
		t.Fatalf("bills = %+v, %v", bills, err)
	}
	if err := s.CloseBill(ctx, "ab12", day("2026-02-15")); err != nil {
		t.Fatal(err)
	}
	if err := s.CloseBill(ctx, "ab12", day("2026-03-15")); !errors.Is(err, finance.ErrBillNotFound) {
		t.Errorf("closing twice: %v", err)
	}
	bills, _ = s.Bills(ctx)
	if dues := finance.BuildDues(bills, nil, nil, nil, day("2026-02-20")); len(dues) != 1 || dues[0].Key != "ab12@2026-01-31" {
		t.Errorf("dues of a stopped bill = %+v", dues)
	}
	for _, reason := range []string{"a", "b"} {
		if err := s.SaveSkip(ctx, finance.Skip{Key: "ab12@2026-01-31", Reason: reason, At: time.Now(), By: "t"}); err != nil {
			t.Fatal(err)
		}
	}
	if k, err := s.Skips(ctx); err != nil || len(k) != 1 || k[0].Reason != "b" {
		t.Errorf("skips = %+v, %v", k, err)
	}
	if err := s.DeleteSkip(ctx, "ab12@2026-01-31"); err != nil {
		t.Fatal(err)
	}
	if k, _ := s.Skips(ctx); len(k) != 0 {
		t.Errorf("skip kept: %+v", k)
	}
	r := finance.Receivables{Source: "x:y", ReadAt: time.Now().UTC(), Invoices: []finance.OpenInvoice{{Source: "x:y", ExternalID: "9", Party: "A", Amount: 800, Due: day("2026-01-02")}, {Source: "x:y", ExternalID: "10"}}}
	for range 2 {
		if err := s.SaveReceivables(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Receivables(ctx)
	if err != nil || len(got) != 1 || len(got[0].Invoices) != 2 || !got[0].Invoices[0].Due.Equal(r.Invoices[0].Due.Time) || !got[0].Invoices[1].Due.IsZero() {
		t.Errorf("receivables = %+v, %v", got, err)
	}
	// Bank lines: known keys are kept as they are, ignored ones included.
	tx := finance.BankTx{Key: "k1", Import: "i1", Account: "Shine", Date: day("2026-01-05"), Amount: -8500, Party: "URSSAF"}
	if n, err := s.SaveBankTxs(ctx, []finance.BankTx{tx, {Key: "k2", Import: "i1", Date: day("2026-01-06"), Amount: 1}}); err != nil || n != 2 {
		t.Fatalf("bank lines: %d, %v", n, err)
	}
	if err := s.IgnoreBankTx(ctx, "k1", "r"); err != nil {
		t.Fatal(err)
	}
	tx.Import = "i2"
	if n, err := s.SaveBankTxs(ctx, []finance.BankTx{tx, {Key: "k3", Import: "i2", Date: day("2026-01-07"), Amount: 1}}); err != nil || n != 1 {
		t.Errorf("second import: %d, %v", n, err)
	}
	txs, err := s.BankTxs(ctx)
	if err != nil || len(txs) != 3 || txs[0].Ignored != "r" || txs[0].Import != "i1" || txs[0].Amount != -8500 || !txs[0].Date.Equal(tx.Date.Time) {
		t.Errorf("bank lines = %+v, %v", txs, err)
	}
	if err := s.IgnoreBankTx(ctx, "none", "r"); !errors.Is(err, finance.ErrBankTxNotFound) {
		t.Errorf("unknown line: %v", err)
	}
	if n, err := s.DeleteBankImport(ctx, "i1"); err != nil || n != 2 {
		t.Errorf("delete import: %d, %v", n, err)
	}
	// Paying twice from the same form is refused by the ledger's index, and
	// the hash of an entry with the new fields survives storage.
	l := &finance.Ledger{Store: s, Now: time.Now, Actor: "t"}
	due := finance.BuildDues(bills, nil, nil, nil, day("2026-02-20"))[0]
	pay := finance.DuePayment{Date: day("2026-02-01"), Amount: 6499, Method: "card", Account: "Shine", Settles: true}
	if _, err := l.PayDue(ctx, due, pay); err != nil {
		t.Fatal(err)
	}
	if _, err := l.PayDue(ctx, due, pay); !errors.Is(err, finance.ErrDuplicate) {
		t.Errorf("second payment: %v", err)
	}
	entries, err := s.Entries(ctx, finance.EntryFilter{})
	if err != nil || finance.Verify(entries) != nil {
		t.Errorf("chain: %v, %v", err, finance.Verify(entries))
	}
	if d := finance.BuildDues(bills, nil, nil, entries, day("2026-02-20"))[0]; d.State != finance.DuePaid || d.Account != "Shine" {
		t.Errorf("due after payment = %+v", d)
	}
	_ = s.db.Collection("ledger").Drop(ctx) // the ledger checks below start empty
	if err := s.ensureLedgerIndexes(ctx); err != nil {
		t.Fatal(err)
	}
}
