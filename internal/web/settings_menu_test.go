package web

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/distribution"
	"github.com/kenyrb974/cairn/internal/settings"
)

// The list of package settings and the menu are the same, but for the two
// entries one needs to come back.
func TestMenuKeys(t *testing.T) {
	var keys []string
	for _, g := range menu {
		for _, it := range g.Items {
			if it.Key != "dashboard" && it.Key != "settings" {
				keys = append(keys, it.Key)
			}
		}
	}
	if !slices.Equal(keys, settings.MenuKeys) {
		t.Errorf("menu:     %v\nsettings: %v", keys, settings.MenuKeys)
	}
}

func TestMenuSettings(t *testing.T) {
	s, st, b := settingsBrowser(t)
	const entry = `title="Ce que tu peux encore vendre sur chaque machine."`
	if _, body := b.get("/"); !strings.Contains(body, entry) {
		t.Fatal("the entry is not there at first")
	}
	send := func(label, address string) (*http.Response, string) {
		pages := slices.DeleteFunc(slices.Clone(settings.MenuKeys), func(k string) bool { return k == "capacity" })
		return b.post(menuPath, menuPath, url.Values{"page": pages, "label": {label, ""}, "url": {address, ""}, "version": {strconv.Itoa(s.Settings.State().MenuMeta.Version)}})
	}
	for _, bad := range []string{"javascript:alert(1)", "https://a:b@example.org", "/local", ""} {
		if res, body := send("Boutique", bad); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "value=\"Boutique\"") {
			t.Errorf("%q: %d", bad, res.StatusCode)
		}
	}
	if res, _ := send("Boutique <b>", "https://shop.example.org/a"); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d", res.StatusCode)
	}
	_, body := b.get("/")
	if strings.Contains(body, entry) || !strings.Contains(body, `<a href="https://shop.example.org/a" target="_blank" rel="noopener noreferrer">`) || !strings.Contains(body, "Boutique &lt;b&gt;") {
		t.Error("the menu did not change")
	}
	if res, _ := b.get("/infra/capacite"); res.StatusCode != http.StatusOK {
		t.Errorf("a hidden page does not answer: %d", res.StatusCode)
	}
	if !strings.Contains(auditText(t, st), "settings.menu") {
		t.Error("not in the audit log")
	}
	if m := s.menu(); !slices.Equal(m.Hidden, []string{"capacity"}) || len(m.Links) != 1 {
		t.Errorf("%+v", m)
	}

	// A distribution decides when the console does not.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, distribution.File), []byte(`{"distribution_version":1,"id":"x","name":"X","version":"1.0.0",
		"defaults":{"menu":{"hidden":["logs"],"links":[{"label":"Panel","url":"https://panel.example.org"}]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var err error
	if s.Distribution, err = distribution.Load(dir, "dev"); err != nil {
		t.Fatal(err)
	}
	if _, body := b.get("/"); strings.Contains(body, "panel.example.org") {
		t.Error("the distribution wins over the console")
	}
	if res, _ := b.post(menuPath, menuPath+"/origine", url.Values{}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("reset: %d", res.StatusCode)
	}
	if _, body := b.get("/"); !strings.Contains(body, "panel.example.org") || !strings.Contains(body, entry) {
		t.Error("the menu of the distribution does not apply")
	}
}
