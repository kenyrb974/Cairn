package web

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/brand"
	"github.com/kenyrb974/cairn/internal/store"
)

func (b *browser) sendTheme(file string) (*http.Response, string) {
	b.t.Helper()
	_, page := b.get(portalSet)
	var body bytes.Buffer
	m := multipart.NewWriter(&body)
	m.WriteField("csrf", csrfRe.FindStringSubmatch(page)[1])
	f, _ := m.CreateFormFile("file", "theme.json")
	io.WriteString(f, file)
	m.Close()
	req := httptest.NewRequest(http.MethodPost, "http://cairn.test"+themesPath, &body)
	req.Header.Set("Content-Type", m.FormDataContentType())
	req.Header.Set("Origin", "http://cairn.test")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: b.cookie})
	rec := httptest.NewRecorder()
	b.h.ServeHTTP(rec, req)
	return rec.Result(), rec.Body.String()
}

// From a theme of Cairn to one's own: download, change, send, choose, remove.
func TestPortalThemes(t *testing.T) {
	_, st, _, h := liveServer(t)
	boss := &browser{t: t, h: h}
	boss.login("keny", testPassword)
	if res, _ := boss.get(themesPath + "/granit"); res.StatusCode != http.StatusNotFound {
		t.Errorf("Cairn's own look is no start: %d", res.StatusCode)
	}
	if res, _ := boss.get(themesPath + "/gone"); res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown: %d", res.StatusCode)
	}
	res, file := boss.get(themesPath + "/foret")
	if res.StatusCode != http.StatusOK || !strings.Contains(res.Header.Get("Content-Disposition"), "theme-mon-foret.json") {
		t.Fatalf("%d %v", res.StatusCode, res.Header)
	}
	file = strings.Replace(file, `"Forêt"`, `"Jungle <1>"`, 1)
	if res, body := boss.sendTheme(file); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	_, page := boss.get(portalSet)
	if !strings.Contains(page, "Jungle &lt;1&gt;") || !strings.Contains(page, `name="theme" value="mon-foret"`) {
		t.Error("the theme is not offered")
	}
	for name, bad := range map[string]string{"text": "x", "no file": "", "faint": strings.ReplaceAll(file, `"muted": "#47594f"`, `"muted": "#cccccc"`)} {
		if res, body := boss.sendTheme(bad); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "banner-bad") {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	boss.post(portalSet, portalSet, url.Values{"title": {"T"}, "theme": {"mon-foret"}})
	set, _ := st.PortalSettings(t.Context())
	if set.Theme != "mon-foret" || len(set.Themes) != 1 {
		t.Fatalf("not chosen: %+v", set)
	}
	remove := themesPath + "/mon-foret/retirer"
	if res, _ := boss.post(portalSet, remove, url.Values{}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("a theme in use was removed: %d", res.StatusCode)
	}
	boss.post(portalSet, portalSet, url.Values{"title": {"T"}, "theme": {"granit"}})
	boss.post(portalSet, remove, url.Values{})
	if set, _ = st.PortalSettings(t.Context()); len(set.Themes) != 0 || set.Theme != "granit" {
		t.Errorf("not removed: %+v", set)
	}
}

// An extension offers its themes. Adding one copies it: it stays without the
// extension, and only changes when someone asks.
func TestPortalThemesOfAnExtension(t *testing.T) {
	s, st, _, h := liveServer(t)
	asking(t, s, st)
	theme, _ := brand.ThemeOf("arcade").File()
	theme.ID, theme.Label = "nuit", "Nuit <2>"
	ship := func(enabled bool) {
		t.Helper()
		e, err := st.ExtensionByID(t.Context(), "org.a.x")
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(e.Packages[0].Manifest), &m); err != nil {
			t.Fatal(err)
		}
		m["themes"] = []brand.ThemeFile{theme}
		raw, _ := json.Marshal(m)
		e.Packages, e.Enabled = []store.ExtensionPackage{{Version: "1.0.0", Manifest: string(raw)}}, enabled
		if _, err := st.SaveExtension(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	ship(false)
	boss := &browser{t: t, h: h}
	boss.login("keny", testPassword)
	if _, page := boss.get(portalSet); strings.Contains(page, "Nuit &lt;2&gt;") {
		t.Error("offered by an extension that is off")
	}
	ship(true)
	if _, page := boss.get(portalSet); !strings.Contains(page, "Nuit &lt;2&gt;") || !strings.Contains(page, "Veilleur &lt;b&gt;") {
		t.Error("not offered")
	}
	add := url.Values{"extension": {"org.a.x"}, "theme": {"nuit"}}
	boss.post(portalSet, themesPath+"/extension", add)
	ship(false)
	if set, _ := st.PortalSettings(t.Context()); len(set.Themes) != 1 || set.Themes[0] != theme {
		t.Fatalf("not copied: %+v", set.Themes)
	}
	if res, _ := boss.post(portalSet, themesPath+"/extension", add); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("taken from an extension that is off: %d", res.StatusCode)
	}
	theme.Corners = 9
	ship(true)
	if _, page := boss.get(portalSet); !strings.Contains(page, "Mettre à jour") {
		t.Error("the change is not offered")
	}
	boss.post(portalSet, themesPath+"/extension", add)
	if set, _ := st.PortalSettings(t.Context()); len(set.Themes) != 1 || set.Themes[0].Corners != 9 {
		t.Errorf("not replaced: %+v", set.Themes)
	}
}
