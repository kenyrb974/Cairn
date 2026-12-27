package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/tenant"
)

func TestPortalLetters(t *testing.T) {
	_, st, _, h := liveServer(t)
	boss := &browser{t: t, h: h}
	boss.login("keny", testPassword)
	page := lettersPath + "/reset/fr"
	letters := func() []tenant.CustomLetter {
		t.Helper()
		set, err := st.PortalSettings(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return set.Letters
	}
	if _, body := boss.get(lettersPath); !strings.Contains(body, page) || !strings.Contains(body, "Nouveau mot de passe pour {nom}") {
		t.Error("list")
	}
	for _, p := range []string{lettersPath + "/x/fr", lettersPath + "/reset/de"} {
		if res, _ := boss.get(p); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d", p, res.StatusCode)
		}
	}
	res, body := boss.post(page, page, url.Values{"subject": {"Bonjour"}, "text": {"Sans lien"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Il manque dans le message : {lien}") || !strings.Contains(body, "Sans lien") {
		t.Errorf("no link: %d", res.StatusCode)
	}
	mine := url.Values{"subject": {"Chez <b>{nom}"}, "text": {"Voici : {lien}"}}
	preview := url.Values{"subject": mine["subject"], "text": mine["text"], "do": {"preview"}}
	if res, body := boss.post(page, page, preview); res.StatusCode != http.StatusOK || !strings.Contains(body, "Voici : https://clients.example.com/nouveau-mot-de-passe/abc123") || !strings.Contains(body, "Chez &lt;b&gt;") {
		t.Errorf("preview: %d", res.StatusCode)
	}
	if len(letters()) != 0 {
		t.Error("a preview is saved")
	}
	if res, _ := boss.post(page, page, mine); res.StatusCode != http.StatusSeeOther {
		t.Fatal(res.StatusCode)
	}
	if l := letters(); len(l) != 1 || l[0].Text != "Voici : {lien}\n" {
		t.Errorf("%+v", l)
	}
	// The other form of the portal leaves the texts alone.
	boss.post(portalSet, portalSet, url.Values{"title": {"T"}})
	if len(letters()) != 1 {
		t.Error("lost with the settings")
	}
	boss.post(page, page, url.Values{"do": {"reset"}})
	if len(letters()) != 0 {
		t.Error("still there")
	}
	k, _ := tenant.LetterOf(tenant.LetterReset)
	boss.post(page, page, url.Values{"subject": {k.Own("fr").Subject}, "text": {k.Own("fr").Text}})
	if len(letters()) != 0 {
		t.Error("Cairn's own text is saved as a choice")
	}
}
