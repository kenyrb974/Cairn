package extension

import (
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

func TestInvoiceIsChecked(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	good := func(f func(*protocol.Invoice)) protocol.Invoice {
		i := protocol.Invoice{ID: "1", CustomerID: "c1", Services: []string{"1", "2"}, AmountCents: 500, Currency: "EUR", Status: "paid", PaidAt: now.AddDate(0, 0, -1)}
		f(&i)
		return i
	}
	if err := checkInvoice(good(func(*protocol.Invoice) {}), protocol.InvoicesPaid, now); err != nil {
		t.Fatal(err)
	}
	for name, f := range map[string]func(*protocol.Invoice){
		"like a refund":     func(i *protocol.Invoice) { i.ID = "1-refund" },
		"dollars":           func(i *protocol.Invoice) { i.Currency = "USD" },
		"no currency":       func(i *protocol.Invoice) { i.Currency = "" },
		"negative":          func(i *protocol.Invoice) { i.AmountCents = -1 },
		"huge":              func(i *protocol.Invoice) { i.AmountCents = maxInvoiceCents + 1 },
		"not paid":          func(i *protocol.Invoice) { i.Status = "open" },
		"draft":             func(i *protocol.Invoice) { i.Status = "draft" },
		"no date":           func(i *protocol.Invoice) { i.PaidAt = time.Time{} },
		"tomorrow":          func(i *protocol.Invoice) { i.PaidAt = now.AddDate(0, 0, 1) },
		"refund, no date":   func(i *protocol.Invoice) { i.Status = "refunded" },
		"refund before":     func(i *protocol.Invoice) { i.Status, i.RefundedAt = "refunded", now.AddDate(0, 0, -5) },
		"nobody":            func(i *protocol.Invoice) { i.CustomerID = "" },
		"twice the service": func(i *protocol.Invoice) { i.Services = []string{"1", "1"} },
		"odd service":       func(i *protocol.Invoice) { i.Services = []string{"a:b"} },
		"due in 9999":       func(i *protocol.Invoice) { i.DueAt = now.AddDate(500, 0, 0) },
	} {
		if err := checkInvoice(good(f), protocol.InvoicesPaid, now); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	free := good(func(i *protocol.Invoice) { i.Status, i.AmountCents = "open", 0 })
	if err := checkInvoice(free, protocol.InvoicesOpen, now); err == nil {
		t.Error("nothing to pay: accepted")
	}
}

func TestInvoicesReachTheBook(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("shop", perms(append([]string{PermInvoices}, shopPerms...)...))
	inv, ctx := b.brings(), t.Context()
	src := b.sup.Books()
	if len(src) != 1 || src[0].Name() != probeID+"/billing" {
		t.Fatalf("%v", src)
	}
	book, bills := &finance.MemoryLedger{}, &finance.MemoryBills{}
	l := &finance.Ledger{Store: book, Now: time.Now, Actor: "keny"}
	sync := func() finance.SyncResult {
		return finance.Sync(ctx, l, src, inv, &finance.Settings{}, time.Time{}, time.UTC)[0]
	}
	if r := sync(); r.Err != nil || r.Added != 3 {
		t.Fatalf("%+v", r)
	}
	if r := sync(); r.Err != nil || r.Added != 0 || r.Skipped != 3 {
		t.Errorf("again: %+v", r)
	}
	got, _ := book.Entries(ctx, finance.EntryFilter{})
	if e := got[0]; e.Amount != 1250 || e.Party != "Alice <alice@example.net>" || e.Reference != "F-11" || e.Source != "extension:"+probeID+"/billing" ||
		len(e.Services) != 1 || e.Services[0] != inv.Services[0].Ref.String() {
		t.Errorf("%+v", e)
	}
	if e := got[2]; e.Amount != -1250 || e.Refunds != got[1].Seq || e.Party != "Bob Old" {
		t.Errorf("refund: %+v", e)
	}
	if errs := finance.SyncUnpaid(ctx, bills, src, time.Now(), time.UTC); len(errs) > 0 {
		t.Fatal(errs)
	}
	recv, _ := bills.Receivables(ctx)
	if len(recv) != 1 || len(recv[0].Invoices) != 1 || recv[0].Invoices[0].Due.Format("2006-01-02") != "2026-12-03" || !recv[0].Of(inv.Services[0].Ref.System, inv.Services[0].Ref.Instance) {
		t.Errorf("%+v", recv)
	}
	if err := b.a.Disable(ctx, "keny", probeID); err != nil {
		t.Fatal(err)
	}
	b.waitState(probeID, StateDisabled)
	if len(b.sup.Books()) != 0 {
		t.Error("once stopped: still a source")
	}
	if _, err := src[0].Payments(ctx, time.Time{}); err == nil || !strings.Contains(err.Error(), ErrNotRunning.Error()) {
		t.Errorf("once stopped: %v", err)
	}
}

func TestInvoicesNeedPermission(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("shop", perms(shopPerms...))
	if len(b.sup.Books()) != 0 {
		t.Error("gives invoices without payments:provide")
	}
}

func TestTryoutReadsInvoices(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	r := tryArchive(t, probeArchive(t, "shop", perms(append([]string{PermInvoices}, shopPerms...)...)))
	if s := r.Steps[len(r.Steps)-1]; s.Kind != "invoices" || s.Err != "" || s.Note != "3 paiement(s), 1 facture(s) à payer" {
		t.Errorf("%+v", s)
	}
}
