package web

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
)

func TestRefundFromConsole(t *testing.T) {
	_, st, _, h := liveServer(t)
	ctx := context.Background()
	b := &browser{t: t, h: h}
	b.login("compta", testPassword)
	book := func() []finance.Entry {
		all, err := st.Entries(ctx, finance.EntryFilter{})
		if err != nil || finance.Verify(all) != nil {
			t.Fatalf("book: %v %v", err, finance.Verify(all))
		}
		return all
	}
	before := book()
	orig := before[0] // 8 €, 1 January
	page := "/facturation/livre/" + strconv.FormatInt(orig.Seq, 10) + "/rembourser"
	form := func(amount, date, known string) url.Values {
		return url.Values{"amount": {amount}, "date": {date}, "known": {known}, "reason": {"panne"}}
	}
	for name, c := range map[string]struct {
		in   url.Values
		want string
	}{
		"negative":   {form("-1,50", "2026-02-01", "0"), "sans signe moins"},
		"too big":    {form("8,01", "2026-02-01", "0"), "dépasse ce qu"},
		"too early":  {form("1,50", "2025-12-31", "0"), "avant le paiement"},
		"future":     {form("1,50", "2027-01-01", "0"), "dans le futur"},
		"no reason":  {url.Values{"amount": {"1"}, "date": {"2026-02-01"}, "known": {"0"}}, "Motif obligatoire"},
		"stale form": {form("1,50", "2026-02-01", "1"), "vient déjà"},
	} {
		if res, body := b.post(page, page, c.in); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, c.want) {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	if len(book()) != len(before) {
		t.Fatal("a refused refund was written")
	}
	if res, _ := b.post(page, page, form("1,50", "2026-02-01", "0")); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("refund: %d", res.StatusCode)
	}
	if res, _ := b.post(page, page, form("1,50", "2026-02-01", "0")); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("sent twice: %d", res.StatusCode)
	}
	all := book()
	last := all[len(all)-1]
	if len(all) != len(before)+1 || last.Amount != -150 || last.Refunds != orig.Seq || last.Party != orig.Party || last.RecordedBy != "compta" {
		t.Fatalf("entry: %+v", last)
	}
	if _, body := b.get(page); !strings.Contains(body, "Déjà remboursé") || !strings.Contains(body, "6,50 €") {
		t.Error("what is left is not shown")
	}
	cancel := "/facturation/livre/" + strconv.FormatInt(orig.Seq, 10) + "/annuler"
	if res, body := b.post(cancel, cancel, url.Values{"reason": {"x"}, "confirm": {strconv.FormatInt(orig.Seq, 10)}}); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "annule d&#39;abord le remboursement") {
		t.Errorf("cancel a refunded receipt: %d", res.StatusCode)
	}
	if _, body := b.get(invoicesPath + "?etat=given"); !strings.Contains(body, orig.Reference) || !strings.Contains(body, "rendu 1,50 €") {
		t.Error("the refund is not on the invoices page")
	}
	if _, body := b.get(invoicesPath + "?etat=owed"); strings.Contains(body, orig.Reference) {
		t.Error("a paid invoice is listed as unpaid")
	}
	events, _ := st.ListAudit(ctx, store.AuditFilter{})
	if len(events) == 0 || events[0].Action != "finance.refund" && events[0].Action != "finance.cancel" {
		t.Errorf("audit: %+v", events[:min(1, len(events))])
	}
}

func TestRefundFromBankLine(t *testing.T) {
	_, st, _, h := liveServer(t)
	ctx := context.Background()
	b := &browser{t: t, h: h}
	b.login("compta", testPassword)
	if _, err := st.SaveBankTxs(ctx, []finance.BankTx{{Key: "back1", Import: "i", Account: "Shine", Date: finance.DayIn(demoNow, mustLoc(t, "UTC")), Amount: -50, Party: "VIR ALICE MARTIN", Method: "transfer"}}); err != nil {
		t.Fatal(err)
	}
	_, body := b.get("/facturation/banque")
	_, link, ok := strings.Cut(body, `href="/facturation/livre/`)
	for ok && !strings.HasPrefix(link[strings.IndexByte(link, '/'):], "/rembourser?banque=back1") {
		_, link, ok = strings.Cut(link, `href="/facturation/livre/`)
	}
	if !ok || !strings.Contains(body, "Remboursement probable") {
		t.Fatal("the refund is not proposed")
	}
	page := "/facturation/livre/" + link[:strings.IndexByte(link, '"')]
	_, body = b.get(page)
	for _, w := range []string{`name="amount" value="0,50"`, `name="banque" value="back1"`, `value="transfer" selected`, `name="account" value="Shine"`} {
		if !strings.Contains(body, w) {
			t.Errorf("form: missing %s", w)
		}
	}
	res, _ := b.post(page, strings.TrimSuffix(page, "?banque=back1"), url.Values{"amount": {"0,50"}, "date": {dateText(finance.DayIn(demoNow, mustLoc(t, "UTC")))}, "known": {"0"}, "reason": {"geste"}, "banque": {"back1"}})
	if res.Header.Get("Location") != "/facturation/banque" {
		t.Fatalf("refund: %d", res.StatusCode)
	}
	if _, body := b.get("/facturation/banque?etat=matched"); !strings.Contains(body, "VIR ALICE MARTIN") {
		t.Error("the line is not tied to its entry")
	}
}

func TestInvoicesAndRefundAPI(t *testing.T) {
	_, st, _, h := liveServer(t)
	read, write := newToken(t, st, store.PermFinance), newToken(t, st, store.PermFinance+":write")
	path := "/api/v1/finance/entries/1/refund"
	in := refundInput{Amount: "1.50", Date: "2026-02-01", Reason: "panne"}
	if code, _ := apiPost(t, h, read, path, in); code != http.StatusForbidden {
		t.Errorf("read-only token: %d", code)
	}
	if code, body := apiPost(t, h, write, path, in); code != http.StatusCreated || body["amount"] != "-1.50" || body["refunds"] != float64(1) {
		t.Fatalf("refund: %d %v", code, body)
	}
	if code, _ := apiPost(t, h, write, path, in); code != http.StatusUnprocessableEntity {
		t.Errorf("sent twice: %d", code)
	}
	code, body := apiGet(t, h, read, "/api/v1/finance/invoices?state=part_refunded&q=FAC-2026-001")
	list, _ := body["data"].([]any)
	if code != http.StatusOK || len(list) != 1 || list[0].(map[string]any)["refunded"] != "1.50" {
		t.Errorf("invoices: %d %v", code, body)
	}
}
