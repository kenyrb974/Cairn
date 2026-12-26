package web

import (
	"archive/zip"
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/brand"
	"github.com/kenyrb974/cairn/internal/distribution"
	"github.com/kenyrb974/cairn/internal/store"
)

const testLogo = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><circle cx="5" cy="5" r="5" fill="#e4572e"/></svg>`

func (b *browser) dress(fields, files map[string]string) (*http.Response, string) {
	b.t.Helper()
	_, page := b.get(appearancePath)
	var body bytes.Buffer
	m := multipart.NewWriter(&body)
	m.WriteField("csrf", csrfRe.FindStringSubmatch(page)[1])
	for k, v := range fields {
		m.WriteField(k, v)
	}
	for k, v := range files {
		f, _ := m.CreateFormFile(k, k)
		io.WriteString(f, v)
	}
	m.Close()
	req := httptest.NewRequest(http.MethodPost, "http://cairn.test"+appearancePath, &body)
	req.Header.Set("Content-Type", m.FormDataContentType())
	req.Header.Set("Origin", "http://cairn.test")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: b.cookie})
	rec := httptest.NewRecorder()
	b.h.ServeHTTP(rec, req)
	return rec.Result(), rec.Body.String()
}

func TestAppearance(t *testing.T) {
	s, st, _, h := liveServer(t)
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	res, body := b.dress(map[string]string{"name": "Étoile <Cloud>", "own_color": "1", "color": "#e4572e"}, map[string]string{"logo": testLogo})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	if _, body = b.get("/"); !strings.Contains(body, `<span class="brand-name">Étoile &lt;Cloud&gt;</span>`) || !strings.Contains(body, brand.Prefix+"logo?v=") ||
		!strings.Contains(body, brand.Prefix+"couleurs.css?v=") || strings.Contains(body, "/static/favicon.svg") {
		t.Errorf("the page keeps the look of Cairn:\n%.1500s", body)
	}
	// The sign-in page shows it to who has no account yet.
	anon := &browser{t: t, h: h}
	if _, body := anon.get("/connexion"); !strings.Contains(body, "Connexion · Étoile &lt;Cloud&gt;") {
		t.Error("sign-in page")
	}
	if res, body := anon.get(brand.Prefix + "logo"); res.StatusCode != 200 || body != testLogo || res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("logo: %d", res.StatusCode)
	}

	// A refused form changes nothing.
	for name, c := range map[string][2]map[string]string{
		"script": {{"name": "X"}, {"logo": `<svg><script/></svg>`}},
		"name":   {{"name": "a:b"}, nil},
		"color":  {{"name": "X", "own_color": "1", "color": "url(x)"}, nil},
	} {
		if res, body := b.dress(c[0], c[1]); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, `role="alert"`) {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	if set, _ := st.Brand(t.Context()); set.Name != "Étoile <Cloud>" || set.Logo == nil {
		t.Errorf("%+v", set)
	}

	// The export is a distribution that loads.
	_, raw := b.get(appearancePath + "/distribution.zip")
	z, err := zip.NewReader(strings.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, f := range z.File {
		r, _ := f.Open()
		data, _ := io.ReadAll(r)
		os.WriteFile(filepath.Join(dir, f.Name), data, 0o644)
	}
	d, err := distribution.Load(dir, s.Version)
	if err != nil {
		t.Fatal(err)
	}
	if l := d.Look(); l.Name != "Étoile <Cloud>" || l.Color != "#e4572e" || string(l.Logo.Data) != testLogo {
		t.Errorf("export: %+v", l)
	}

	// Emptied, it is Cairn again.
	b.dress(map[string]string{"no_logo": "1"}, nil)
	if _, body := b.get("/"); !strings.Contains(body, `<span class="brand-name">Cairn</span>`) || !strings.Contains(body, "brand-mark") || strings.Contains(body, brand.Prefix) {
		t.Error("Cairn's own look did not come back")
	}
	log, _ := st.ListAudit(t.Context(), store.AuditFilter{})
	if !slices.ContainsFunc(log, func(e store.AuditEvent) bool { return e.Action == "settings.brand" && e.Step == store.StepDone }) {
		t.Error("not in the audit log")
	}
}

func TestDistributionInConsole(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, distribution.File), []byte(`{"distribution_version":1,"id":"demo","name":"Démo Cloud","version":"2.1.0"}`), 0o644)
	d, err := distribution.Load(dir, "dev")
	if err != nil {
		t.Fatal(err)
	}
	s, st := demoServer(t)
	s.Distribution, s.Brand = d, &brand.Live{Base: d.Look(), Store: st}
	addUser(t, st, "keny", "admin")
	b := &browser{t: t, h: handler(t, s)}
	b.login("keny", testPassword)
	if _, body := b.get(appearancePath); !strings.Contains(body, "Démo Cloud 2.1.0") || !strings.Contains(body, "celui de la distribution") || !strings.Contains(body, "<title>Apparence · Démo Cloud</title>") {
		t.Errorf("%.3000s", body)
	}
}

// The links customers see: those of the distribution until the console
// changes them, and the exported distribution carries them on.
func TestPortalShortcutsInConsole(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, distribution.File), []byte(`{"distribution_version":1,"id":"demo","name":"Démo Cloud","version":"2.1.0",
		"defaults":{"portal":{"theme":"arcade","mode":"dark","links":[{"label":"Boutique","url":"https://shop.example.com"}]}}}`), 0o644)
	d, err := distribution.Load(dir, "dev")
	if err != nil {
		t.Fatal(err)
	}
	s, st, _, h := liveServer(t)
	s.Distribution = d
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	if _, body := b.get(portalSet); !strings.Contains(body, `value="https://shop.example.com"`) || !strings.Contains(body, `value="arcade" checked`) {
		t.Error("the page does not show what the distribution sets")
	}
	form := func(theme, label, link string) url.Values {
		return url.Values{"title": {"T"}, "theme": {theme}, "mode": {"dark"}, "link_label": {label, ""}, "link_url": {link, ""}}
	}
	// Saved as it was: still that of the distribution.
	b.post(portalSet, portalSet, form("arcade", "Boutique", "https://shop.example.com"))
	if set, _ := st.PortalSettings(t.Context()); set.Theme != "" || set.Mode != "" || set.Links != nil {
		t.Errorf("not a choice: %+v", set)
	}
	if res, _ := b.post(portalSet, portalSet, form("arcade", "Piège", "javascript:alert(1)")); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("script as a link: %d", res.StatusCode)
	}
	b.post(portalSet, portalSet, form("foret", "", ""))
	if set, _ := st.PortalSettings(t.Context()); set.Theme != "foret" || set.Links == nil || len(set.Links) != 0 {
		t.Errorf("links removed on purpose: %+v", set)
	}
	b.post(portalSet, portalSet, form("foret", "Factures", "https://bill.example.com"))
	_, archive := b.get(appearancePath + "/distribution.zip")
	z, err := zip.NewReader(strings.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	f, err := z.Open(distribution.File)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(f)
	if !strings.Contains(string(raw), "https://bill.example.com") || !strings.Contains(string(raw), `"theme": "foret"`) {
		t.Errorf("exported: %s", raw)
	}
}
