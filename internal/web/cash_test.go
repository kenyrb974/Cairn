package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// demoMismatches adds invoices that do not fit the services: one very late,
// one for a stopped service, and the same one twice.
func demoMismatches(t testing.TB, st *memory.Store, now time.Time) {
	t.Helper()
	day := func(n int) finance.Date { return finance.DayIn(now.AddDate(0, 0, n), time.UTC) }
	r := finance.Receivables{Source: "clientxcms:main", ReadAt: now}
	list, err := st.Receivables(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range list {
		if x.Source == r.Source {
			r = x
		}
	}
	add := func(id, party, service string, due int) {
		r.Invoices = append(r.Invoices, finance.OpenInvoice{Source: r.Source, ExternalID: id, Party: party, Reference: "FAC-" + id, Amount: 1200, Due: day(due), Services: []string{service}})
	}
	add("9001", "David Petit", "clientxcms:main:104", -20)
	add("9002", "Alice Martin", "clientxcms:main:105", -40)
	add("9003", "Bob Leroy", "clientxcms:main:102", 10)
	add("9004", "Bob Leroy", "clientxcms:main:102", 10)
	if err := st.SaveReceivables(context.Background(), r); err != nil {
		t.Fatal(err)
	}
}

func TestBillingChecks(t *testing.T) {
	s, st := demoServer(t)
	demoMismatches(t, st, demoNow)
	h := handler(t, s)
	_, body := get(t, h, controlsPath)
	for _, w := range []string{"Facture en retard, service toujours actif", "FAC-9001", "Facture ouverte pour un service arrêté", "FAC-9002", "Deux factures pour la même échéance", "FAC-9004", "Rien trouvé pour",
		"/facturation/services/clientxcms:main:104"} {
		if !strings.Contains(body, w) {
			t.Errorf("missing %q", w)
		}
	}
	if strings.Contains(body, "Contrôle incomplet") {
		t.Error("everything was read")
	}
	s.Lang = "en"
	if _, body := get(t, handler(t, s), controlsPath); !strings.Contains(body, "Late invoice, service still active") || strings.Contains(body, "Relance") {
		t.Error("not translated")
	}
	if n := strings.Count(body, "FAC-9003"); n != 0 {
		t.Errorf("the first of two invoices is not the extra one: %d", n)
	}
}

// The balance typed in the settings starts the forecast, and a trial saves
// nothing.
func TestCash(t *testing.T) {
	s, st, _, _ := liveServer(t)
	withConsoleSettings(t, s, st)
	b := &browser{t: t, h: handler(t, s)}
	b.login("keny", testPassword)
	form := func() url.Values {
		return url.Values{"activity": {"bic_services"}, "creation": {"2026-01-10"}, "cash_balance": {"-12,40"}, "cash_on": {s.today().Format("2006-01-02")}, "cash_floor": {"300"},
			"rec_name": {"Banque"}, "rec_category": {""}, "rec_monthly": {"9"}, "rec_since": {""}, "rec_until": {""}}
	}
	for name, change := range map[string]func(url.Values){
		"indique la date du solde":            func(v url.Values) { v.Del("cash_on") },
		"indique le solde de tes comptes, ou": func(v url.Values) { v.Del("cash_balance") },
		"Un montant est illisible":            func(v url.Values) { v.Set("cash_balance", "beaucoup") },
	} {
		v := form()
		change(v)
		if res, body := b.post(financePath, financePath, v); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, name) {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	if res, body := b.post(financePath, financePath, form()); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d\n%s", res.StatusCode, body)
	}
	f, err := s.Settings.Finance()
	if err != nil || f.Cash == nil || f.Cash.Balance != -1240 || f.Cash.Floor != 30000 {
		t.Fatalf("cash = %+v, %v", f.Cash, err)
	}
	if again, err := financeFromForm(financeValues(f), nil); err != nil || again.Cash == nil || *again.Cash != *f.Cash {
		t.Errorf("the form does not give the balance back: %+v, %v", again, err)
	}
	_, body := b.get(cashPath)
	if !strings.Contains(body, "-12,40 €") || strings.Contains(body, "Combien y a-t-il") || strings.Contains(body, "Ceci est un essai") || !strings.Contains(body, "Banque") {
		t.Error("the saved balance is not the start")
	}
	if _, body := b.get(cashPath + "?solde=500&months=3"); !strings.Contains(body, "500,00 €") || !strings.Contains(body, "Ceci est un essai") {
		t.Error("no trial")
	}
	if again, _ := s.Settings.Finance(); again.Cash.Balance != -1240 {
		t.Error("a trial changed the balance")
	}
	for _, q := range []string{"solde=abc", "perte=101", "perte=NaN"} {
		if res, body := b.get(cashPath + "?" + q); res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "Essai refusé") {
			t.Errorf("%s: %d", q, res.StatusCode)
		}
	}
}

func TestDrawTrend(t *testing.T) {
	c := drawTrend([]trendPoint{{Values: []int64{0, 0}}, {Values: []int64{-100, 300}}}, []string{"a", "c"}, func(int64) string { return "" })
	if len(c.Lines) != 2 || c.Slots[1].Dots[0].Y <= c.ZeroY || c.Slots[1].Dots[1].Y >= c.ZeroY {
		t.Errorf("chart = %+v", c)
	}
	drawTrend([]trendPoint{{Values: []int64{0, 0}}}, []string{"a", "c"}, func(int64) string { return "" }) // flat: no division by zero
}
