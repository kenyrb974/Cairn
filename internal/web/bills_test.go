package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// demoBills adds bills around now: the third quarter's URSSAF paid by card,
// a late one, monthly ones, and late customers.
func demoBills(t testing.TB, s *Server, st *memory.Store, now time.Time) {
	t.Helper()
	ctx := context.Background()
	day := func(n int) finance.Date { return finance.DayIn(now.AddDate(0, 0, n), time.UTC) }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, b := range []finance.Bill{
		{ID: "b0a1", Kind: finance.Purchase, Party: "Assurance RC Pro", Label: "Échéance annuelle", Amount: 18900, Due: day(-3), Method: "transfer", Account: "Vivid", Category: "assurance"},
		{ID: "b0a2", Kind: finance.Purchase, Party: "OVH", Label: "Serveur eu1", Amount: 6999, Due: day(5), Repeat: finance.Monthly, Method: "card", Account: "Shine", Node: "eu1", Planned: "eu1"},
		{ID: "b0a3", Kind: finance.Purchase, Party: "Plesk", Label: "Licence web1", Amount: 1350, Due: day(12), Repeat: finance.Monthly, Method: "card", Account: "Vivid", Node: "web1", Planned: "web1"},
		{ID: "b0a4", Kind: finance.Receipt, Party: "Association Les Joueurs", Label: "Hébergement 2026", Amount: 12000, Due: day(-12), Reference: "DEV-2026-04"},
	} {
		b.CreatedAt, b.CreatedBy = now, "demo"
		must(st.InsertBill(ctx, b))
	}
	entries, err := st.Entries(ctx, finance.EntryFilter{})
	must(err)
	settings, err := s.settings()
	must(err)
	l := &finance.Ledger{Store: st, Now: func() time.Time { return now }, Actor: "demo"}
	for _, e := range slices.Backward(entries) {
		if e.Refundable(finance.Refunds{}) && !e.Date.After(now) {
			_, err := l.Refund(ctx, e.Seq, finance.Refund{Amount: 150, Date: day(0), Note: "panne de deux jours"})
			must(err)
			break
		}
	}
	for _, d := range finance.BuildDues(nil, nil, settings, entries, day(0)) {
		if d.Key == "urssaf@2026-09" {
			_, err := l.PayDue(ctx, d, finance.DuePayment{Date: finance.Date{Time: time.Date(2026, 10, 28, 0, 0, 0, 0, time.UTC)}, Amount: d.Amount, Method: "card", Account: "Shine", Settles: true})
			must(err)
		}
	}
	finance.SyncUnpaid(ctx, st, []finance.PaymentSource{fakeBilling{newFakeSources()}}, now, time.UTC)
	for file, name := range map[string]string{"shine.ofx": "Shine", "vivid.camt053.xml": "Vivid"} {
		x, err := finance.ParseStatement(statementFile(t, file), name)
		must(err)
		for i := range x.Txs {
			x.Txs[i].Import, x.Txs[i].Format, x.Txs[i].ImportedAt, x.Txs[i].ImportedBy = name, x.Format, now, "demo"
		}
		_, err = st.SaveBankTxs(ctx, x.Txs)
		must(err)
	}
}

func TestPayURSSAFByCard(t *testing.T) {
	s, st, _, h := liveServer(t)
	b := &browser{t: t, h: h}
	b.login("compta", testPassword)
	_, body := b.get("/facturation/a-payer")
	for _, w := range []string{"Cotisations T3 2026", "en retard de 43 jours", "période en cours", "Noter le paiement"} {
		if !strings.Contains(body, w) {
			t.Errorf("to pay: missing %q", w)
		}
	}
	page := dueURL("urssaf@2026-09")
	form := url.Values{"seen": {"0"}, "amount": {"85"}, "date": {"2026-12-13"}, "method": {"card"}, "account": {"Shine"}, "settles": {"1"}}
	if res, body := b.post(page, page+"/payer", url.Values{"seen": {"0"}, "amount": {"85"}, "date": {"2026-12-14"}, "method": {"card"}}); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "dans le futur") {
		t.Errorf("future payment: %d", res.StatusCode)
	}
	for range 2 { // the second is a double click
		b.post(page, page+"/payer", form)
	}
	entries, _ := st.Entries(context.Background(), finance.EntryFilter{Kind: finance.Levy})
	if len(entries) != 1 || entries[0].Amount != 8500 || entries[0].Method != "card" || entries[0].Account != "Shine" || entries[0].RecordedBy != "compta" {
		t.Fatalf("ledger = %+v", entries)
	}
	_, body = b.get("/facturation/a-payer")
	if !strings.Contains(body, "Payée le 13/12/2026") || strings.Contains(body, "en retard de 43 jours") {
		t.Error("the quarter should be paid")
	}
	_, body = b.get("/facturation/reglements?sens=out")
	if !strings.Contains(body, "URSSAF") || !strings.Contains(body, "Shine") {
		t.Error("payment missing from who paid with what")
	}
	// The running quarter cannot be paid yet.
	if res, _ := b.post(dueURL("urssaf@2026-12"), dueURL("urssaf@2026-12")+"/payer", form); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("running period: %d", res.StatusCode)
	}
	if ev, _ := s.Store.ListAudit(context.Background(), store.AuditFilter{Target: "due:urssaf@2026-09"}); len(ev) == 0 {
		t.Error("payment not audited")
	}
}

func TestBillLifecycle(t *testing.T) {
	_, st, _, h := liveServer(t)
	b := &browser{t: t, h: h}
	b.login("compta", testPassword)
	const add = "/facturation/echeances/nouvelle"
	good := url.Values{"kind": {"purchase"}, "party": {"OVH"}, "amount": {"64,99"}, "due": {"2026-12-10"}, "repeat": {"monthly"}, "planned": {"eu1"}}
	for k, v := range map[string]string{"party": " ", "amount": "-3", "due": "2001-01-01", "repeat": "daily", "planned": "nope", "kind": "x"} {
		bad := url.Values{}
		for a, x := range good {
			bad[a] = x
		}
		bad.Set(k, v)
		if res, _ := b.post(add, add, bad); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%s=%q: %d", k, v, res.StatusCode)
		}
	}
	if res, _ := b.post(add, add, good); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("add: %d", res.StatusCode)
	}
	bills, _ := st.Bills(context.Background())
	if len(bills) != 1 || bills[0].Node != "eu1" || bills[0].Planned != "eu1" {
		t.Fatalf("bills = %+v", bills)
	}
	page := dueURL(bills[0].ID + "@2026-12-10")
	// Partial payment, then nothing more to pay, then back.
	b.post(page, page+"/payer", url.Values{"seen": {"0"}, "amount": {"20"}, "date": {"2026-12-13"}, "method": {"card"}})
	if _, body := b.get("/facturation/a-payer"); !strings.Contains(body, "44,99 €") {
		t.Error("remaining amount missing")
	}
	if res, _ := b.post(page, page+"/classer", url.Values{"reason": {""}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("skip without a reason: %d", res.StatusCode)
	}
	b.post(page, page+"/classer", url.Values{"reason": {"avoir"}})
	if _, body := b.get(page); !strings.Contains(body, "Remettre dans la liste") {
		t.Error("deadline not closed")
	}
	b.post(page, page+"/rouvrir", url.Values{})
	if _, body := b.get(page); !strings.Contains(body, "Enregistrer le paiement") {
		t.Error("deadline not reopened")
	}
	b.post(page, page+"/arreter", url.Values{})
	_, body := b.get("/facturation/a-payer")
	if !strings.Contains(body, "10/12/2026") || strings.Contains(body, "10/01/2027") {
		t.Error("stopping must keep the past deadline and drop the next ones")
	}
	if res, _ := b.get(dueURL("nope")); res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown deadline: %d", res.StatusCode)
	}
}

func TestLateCustomers(t *testing.T) {
	_, _, _, h := liveServer(t)
	b := &browser{t: t, h: h}
	b.login("compta", testPassword)
	if _, body := b.get("/facturation/impayes"); !strings.Contains(body, "pas encore été lues") {
		t.Error("nothing was read yet")
	}
	res, _ := b.post("/facturation/impayes", "/facturation/import", url.Values{"back": {"/facturation/impayes"}})
	if res.Header.Get("Location") != "/facturation/impayes" {
		t.Errorf("back to %q", res.Header.Get("Location"))
	}
	_, body := b.get("/facturation/impayes")
	for _, w := range []string{"en retard de 34 jours", "FAC-9103", "2 factures, 32,00 €", "44,00 €", "2 clients", "à venir"} {
		if !strings.Contains(body, w) {
			t.Errorf("missing %q", w)
		}
	}
	if strings.Index(body, "Chloé Dubois") > strings.Index(body, "David Petit") {
		t.Error("the latest payer comes first")
	}
	if _, body := b.get("/"); !strings.Contains(body, "Clients en retard") {
		t.Error("dashboard without late customers")
	}
}

func TestBillsNeedTheBillingRole(t *testing.T) {
	_, _, _, h := liveServer(t)
	b := &browser{t: t, h: h}
	b.login("ops", testPassword)
	for _, p := range []string{"/facturation/a-payer", "/facturation/impayes", "/facturation/reglements", "/facturation/echeances/nouvelle", dueURL("urssaf@2026-09")} {
		if res, _ := b.get(p); res.StatusCode != http.StatusForbidden {
			t.Errorf("%s: %d", p, res.StatusCode)
		}
	}
}

func TestEnglishBills(t *testing.T) {
	s, st, _, h := liveServer(t)
	demoBills(t, s, st, demoNow)
	s.Lang = "en"
	b := &browser{t: t, h: h}
	b.login("compta", testPassword)
	for page, want := range map[string]string{
		"/facturation/a-payer": "Contributions Q4 2026", "/facturation/impayes": "34 days late", "/facturation/reglements": "Who paid, with what",
		"/facturation/livre?kind=levy": "Contributions and taxes", "/facturation/echeances/nouvelle": "Every month", "/facturation/echeances/nouvelle?kind=receipt": "New expected payment",
		dueURL("b0a2@2026-12-18"): "Record the payment", dueURL("urssaf@2026-09"): "This deadline is settled", dueURL("urssaf@2026-12"): "nothing to pay yet",
	} {
		res, body := b.get(page)
		if res.StatusCode != 200 || !strings.Contains(body, want) {
			t.Errorf("%s: %d, want %q", page, res.StatusCode, want)
		}
		for _, line := range strings.Split(tagRe.ReplaceAllString(body, "\n"), "\n") {
			line = strings.TrimSpace(line)
			// Written by the operator, never translated.
			own := slices.ContainsFunc([]string{"Échéance annuelle", "Hébergement 2026", "Association Les", "Serveur eu1", "Noms de domaine"}, func(v string) bool { return strings.Contains(line, v) })
			if line != "" && !own && isFrench(line) {
				t.Errorf("%s: French left: %q", page, line)
			}
		}
	}
}

func TestAPIPayDue(t *testing.T) {
	s, st := demoServer(t)
	h := handler(t, s)
	tok := newToken(t, st, store.ScopeBilling, store.ScopeBillingWrite)
	code, body := apiGet(t, h, tok, "/api/v1/finance/dues?state=late")
	if code != 200 || len(data(body)) != 1 {
		t.Fatalf("late: %d %v", code, body)
	}
	path := "/api/v1/finance/dues/urssaf@2026-09/pay"
	in := map[string]any{"date": "2026-12-13", "amount": "85", "method": "card", "settles": true, "seen": 0}
	if code, body := apiPost(t, h, tok, path, in); code != http.StatusCreated || body["kind"] != "levy" {
		t.Errorf("pay: %d %v", code, body)
	}
	if code, _ := apiPost(t, h, tok, path, in); code != http.StatusUnprocessableEntity {
		t.Errorf("pay twice: %d", code)
	}
	if code, _ := apiPost(t, h, tok, "/api/v1/finance/dues/x/pay", in); code != http.StatusNotFound {
		t.Errorf("unknown: %d", code)
	}
	if code, _ := apiPost(t, h, newToken(t, st, store.ScopeBilling), path, in); code != http.StatusForbidden {
		t.Errorf("read-only token: %d", code)
	}
}
