package web

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/store"
)

// zipped returns the report and the names of an archive.
func zipped(t *testing.T, body string) (report string, names string) {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader([]byte(body)), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range z.File {
		names += f.Name + " "
		if f.Name == "rapport.html" {
			r, _ := f.Open()
			b, _ := io.ReadAll(r)
			report = string(b)
		}
	}
	return report, names
}

func TestMonthlyPage(t *testing.T) {
	s, st, _, _ := liveServer(t)
	withConsoleSettings(t, s, st)
	h := handler(t, s)
	b := loginAs(t, st, h, "keny")
	res, body := b.get(monthlyPath)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	hasTexts(t, "page", body, "novembre 2026", "Résultat par machine", "Minecraft 4 Go", "logiciels", "Contenu du dossier", monthlyPath+".zip?month=2026-11")
	if _, body = b.get(monthlyPath + "?month=2026-12"); !strings.Contains(body, "Ce mois n") {
		t.Error("a running month looks finished")
	}
	if res, _ = b.get(monthlyPath + "?month=2031-01"); res.StatusCode != http.StatusSeeOther {
		t.Errorf("a month to come: %d", res.StatusCode)
	}
	if res, _ = b.get(monthlyPath + ".zip?month=x"); res.StatusCode != http.StatusBadRequest {
		t.Errorf("not a month: %d", res.StatusCode)
	}

	// The choice of the team is what the page and the archive hold.
	b.post(monthlyPath, monthlyPath, url.Values{"section": {"offers", "incidents"}, "file": {"receipts"}, "version": {"0"}})
	if _, body = b.get(monthlyPath); strings.Contains(body, "<h2>Résultat par machine") || !strings.Contains(body, "<h2>Recettes par offre") {
		t.Error("the choice is not followed")
	}
	_, body = b.get(monthlyPath + ".zip?month=2026-11")
	if rep, names := zipped(t, body); names != "rapport.html recettes.csv " || !strings.Contains(rep, "Incidents") {
		t.Errorf("archive: %s", names)
	}
	if b.post(monthlyPath, monthlyPath, url.Values{"version": {"1"}}); s.Settings.State().MonthlyMeta.Version != 1 {
		t.Error("an empty file was accepted")
	}

	// An accountant reads money, not the incidents.
	acc := loginAs(t, st, h, "expert", store.RoleAccountant)
	if _, body = acc.get(monthlyPath); strings.Contains(body, "<h2>Incidents") || !strings.Contains(body, "Ton rôle ne montre pas") {
		t.Error("the accountant sees the incidents")
	}
	_, body = acc.get(monthlyPath + ".zip")
	if rep, _ := zipped(t, body); strings.Contains(rep, "Incidents") || !strings.Contains(rep, "Recettes par offre") {
		t.Error("the archive of the accountant")
	}
}

func TestMonthlyAPI(t *testing.T) {
	s, st := demoServer(t)
	h := handler(t, s)
	get := func(tok, q string) *httptest.ResponseRecorder {
		req := local(httptest.NewRequest(http.MethodGet, "/api/v1/finance/monthly.zip"+q, nil))
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	rec := get(newToken(t, st, store.PermFinance), "?month=2026-11")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("%d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rep, _ := zipped(t, rec.Body.String()); strings.Contains(rep, "Incidents") || !strings.Contains(rep, "novembre 2026") {
		t.Error("a finance token gets the incidents")
	}
	if code := get(newToken(t, st, store.PermFinance), "?month=2031-01").Code; code != http.StatusBadRequest {
		t.Errorf("a month to come: %d", code)
	}
	if code := get(newToken(t, st, store.PermCustomers), "").Code; code != http.StatusForbidden {
		t.Errorf("without finance: %d", code)
	}
}
