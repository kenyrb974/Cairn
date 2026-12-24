package web

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

func statementFile(t testing.TB, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "bank", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func (b *browser) upload(account, csrf string, file []byte) (int, string) {
	b.t.Helper()
	if csrf == "" {
		_, html := b.get("/facturation/banque")
		csrf = csrfRe.FindStringSubmatch(html)[1]
	}
	var body bytes.Buffer
	m := multipart.NewWriter(&body)
	m.WriteField("csrf", csrf)
	m.WriteField("account", account)
	f, _ := m.CreateFormFile("file", "releve")
	f.Write(file)
	m.Close()
	req := httptest.NewRequest(http.MethodPost, "http://cairn.test/facturation/banque", &body)
	req.Header.Set("Content-Type", m.FormDataContentType())
	req.Header.Set("Origin", "http://cairn.test")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: b.cookie})
	rec := httptest.NewRecorder()
	b.h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func keyOf(t *testing.T, st *memory.Store, party string) string {
	t.Helper()
	txs, _ := st.BankTxs(context.Background())
	for _, x := range txs {
		if x.Party == party {
			return x.Key
		}
	}
	t.Fatalf("no line for %s in %+v", party, txs)
	return ""
}

func TestBankStatement(t *testing.T) {
	_, st, _, h := liveServer(t)
	ctx := context.Background()
	b := &browser{t: t, h: h}
	b.login("compta", testPassword)
	b.post("/facturation/impayes", "/facturation/import", url.Values{})
	shine := statementFile(t, "shine.ofx")
	for name, c := range map[string]struct {
		account, csrf string
		file          []byte
		code          int
	}{
		"no name":    {"", "", shine, 422},
		"no file":    {"Shine", "", nil, 422},
		"pdf":        {"Shine", "", []byte("%PDF"), 422},
		"wrong csrf": {"Shine", "x", shine, 403},
		"too big":    {"Shine", "", make([]byte, maxStatementBytes+maxFormBytes), 413},
		"over 5 MB":  {"Shine", "", make([]byte, maxStatementBytes+1), 422},
	} {
		if code, _ := b.upload(c.account, c.csrf, c.file); code != c.code {
			t.Errorf("%s: %d, want %d", name, code, c.code)
		}
	}
	for range 2 {
		if code, body := b.upload("Shine", "", shine); code != http.StatusSeeOther {
			t.Fatalf("import: %d %s", code, body)
		}
	}
	if txs, _ := st.BankTxs(ctx); len(txs) != 5 {
		t.Fatalf("%d lines after two imports", len(txs))
	}
	_, body := b.get("/facturation/banque")
	for _, w := range []string{"Échéance probable", "Cotisations T3 2026", "Facture probable", "FAC-9104", "Café &amp; Cie"} {
		if !strings.Contains(body, w) {
			t.Errorf("missing %q", w)
		}
	}
	if strings.Contains(body, "00000000001") {
		t.Error("the account number is shown")
	}

	// The URSSAF payment, from the statement to the ledger.
	key := keyOf(t, st, "URSSAF")
	page := dueURL("urssaf@2026-09") + "?banque=" + key
	_, body = b.get(page)
	for _, w := range []string{`name="amount" value="85,00"`, `name="date" value="2026-12-12"`, `value="card" selected`, `name="account" value="Shine"`, `name="banque" value="` + key + `"`} {
		if !strings.Contains(body, w) {
			t.Errorf("payment form: missing %s", w)
		}
	}
	pay := url.Values{"banque": {key}, "seen": {"0"}, "amount": {"85,00"}, "date": {"2026-12-12"}, "method": {"card"}, "account": {"Shine"}, "settles": {"1"}}
	if res, _ := b.post(page, dueURL("urssaf@2026-09")+"/payer", pay); res.Header.Get("Location") != "/facturation/banque" {
		t.Errorf("after paying: %d %q", res.StatusCode, res.Header.Get("Location"))
	}

	// Without its deadline, it is still not a purchase.
	if _, body := b.get("/facturation/livre/nouvelle?banque=" + key); !strings.Contains(body, `value="levy" selected`) {
		t.Error("URSSAF proposed as a purchase")
	}

	// A purchase with no deadline, sent twice.
	key = keyOf(t, st, "Café & Cie")
	_, body = b.get("/facturation/livre/nouvelle?banque=" + key)
	if !strings.Contains(body, `name="amount" value="23,40"`) || !strings.Contains(body, `value="purchase" selected`) {
		t.Error("purchase form not prefilled")
	}
	buy := url.Values{"banque": {key}, "kind": {"purchase"}, "amount": {"23,40"}, "date": {"2026-12-10"}, "method": {"card"}, "account": {"Shine"}, "party": {"Café"}, "reference": {"ticket"}}
	if res, _ := b.post("/facturation/livre/nouvelle", "/facturation/livre/nouvelle", buy); res.StatusCode != http.StatusSeeOther {
		t.Errorf("purchase: %d", res.StatusCode)
	}
	if res, body := b.post("/facturation/livre/nouvelle", "/facturation/livre/nouvelle", buy); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "déjà dans le livre") {
		t.Errorf("purchase twice: %d", res.StatusCode)
	}
	all, _ := st.Entries(ctx, finance.EntryFilter{})
	tied := 0
	for _, e := range all {
		if e.Bank != "" {
			tied++
		}
	}
	if tied != 2 || finance.Verify(all) != nil {
		t.Errorf("%d entries from the statement, chain %v", tied, finance.Verify(all))
	}

	// Ignore, put back, remove the file.
	key = keyOf(t, st, "Vers Vivid")
	res, _ := b.post("/facturation/banque", "/facturation/banque/"+key+"/ignorer", url.Values{"etat": {"all"}, "reason": {"interne"}})
	if res.Header.Get("Location") != "/facturation/banque?etat=all" {
		t.Errorf("back to %q", res.Header.Get("Location"))
	}
	if _, body := b.get("/facturation/banque?etat=ignored"); !strings.Contains(body, "interne") || !strings.Contains(body, "Remettre") {
		t.Error("ignored line missing")
	}
	b.post("/facturation/banque", "/facturation/banque/"+key+"/reprendre", url.Values{})
	if _, body := b.get("/facturation/banque?etat=ignored"); strings.Contains(body, "interne") {
		t.Error("line still ignored")
	}
	_, body = b.get("/facturation/banque")
	m := regexp.MustCompile(`/facturation/banque/releves/[0-9a-f]+/retirer`).FindString(body)
	b.post("/facturation/banque", m, url.Values{})
	if txs, _ := st.BankTxs(ctx); len(txs) != 0 {
		t.Errorf("%d lines left", len(txs))
	}
	if after, _ := st.Entries(ctx, finance.EntryFilter{}); len(after) != len(all) {
		t.Error("removing a statement changed the ledger")
	}
}

func TestBankNeedsTheBillingRole(t *testing.T) {
	_, _, _, h := liveServer(t)
	b := &browser{t: t, h: h}
	b.login("ops", testPassword)
	if res, _ := b.get("/facturation/banque"); res.StatusCode != http.StatusForbidden {
		t.Errorf("read: %d", res.StatusCode)
	}
	if code, _ := b.upload("Shine", "x", statementFile(t, "shine.ofx")); code != http.StatusForbidden {
		t.Errorf("import: %d", code)
	}
}

func TestEnglishBank(t *testing.T) {
	s, _, _, h := liveServer(t)
	s.Lang = "en"
	b := &browser{t: t, h: h}
	b.login("compta", testPassword)
	_, body := b.upload("Shine", "", []byte("x"))
	if !strings.Contains(body, "Unknown format") {
		t.Error("error not translated")
	}
	b.upload("Vivid", "", statementFile(t, "vivid.camt053.xml"))
	_, body = b.get("/facturation/banque?etat=all")
	if !strings.Contains(body, "3 new transactions, 0 already known") || !strings.Contains(body, "Bank transactions") {
		t.Error("page not translated")
	}
	for _, line := range strings.Split(tagRe.ReplaceAllString(body, "\n"), "\n") {
		if line = strings.TrimSpace(line); line != "" && isFrench(line) && line != "Association Les Joueurs" && line != "Versement groupé" && line != "Serveur eu1" && !strings.HasPrefix(line, "Shine: Comptabilité") {
			t.Errorf("French left: %q", line)
		}
	}
}
