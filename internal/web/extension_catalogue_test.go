package web

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/store"
)

func TestExtensionCatalogue(t *testing.T) {
	s, st, _, _ := liveServer(t)
	withConsoleSettings(t, s, st)
	withExtensionManager(t, s, st)
	h := handler(t, s)
	raw, sum := exampleArchive(t, nil)
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	signer := other
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/list.json":
			json.NewEncoder(w).Encode(extension.Catalogue{Schema: 1, Name: "Liste <test>", Extensions: []extension.Entry{
				{ID: exampleID, Name: "Exemple", Repository: "someone/demo", Key: base64.StdEncoding.EncodeToString(pub)}}})
		case "/repos/someone/demo/releases/latest":
			json.NewEncoder(w).Encode(map[string]any{"tag_name": "v1.0.0", "assets": []map[string]string{
				{"name": "x.tar.gz", "browser_download_url": srv.URL + "/x"}, {"name": "x.tar.gz.sig", "browser_download_url": srv.URL + "/sig"}}})
		case "/x":
			w.Write(raw)
		case "/sig":
			sig, _ := extension.Sign(signer, sum)
			w.Write(sig)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	s.GitHub, s.CatalogueClient = &extension.GitHub{API: srv.URL, Client: srv.Client()}, srv.Client()
	admin, ceo := loginAs(t, st, h, "admin1", store.RoleAdmin), loginAs(t, st, h, "ceo1", store.RoleCEO)

	const page = cataloguePath
	address := srv.URL + "/list.json"
	if res, _ := admin.post(page, page+"/adresses", url.Values{"addresses": {"http://example.com/x"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("an address without TLS: %d", res.StatusCode)
	}
	if res, _ := ceo.post("/", page+"/adresses", url.Values{"addresses": {address}}); res.StatusCode != http.StatusForbidden {
		t.Errorf("the CEO chose a catalogue: %d", res.StatusCode)
	}
	if res, _ := admin.post(page, page+"/adresses", url.Values{"addresses": {address + "\n\n" + address}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d", res.StatusCode)
	}
	install := url.Values{"catalogue": {address}, "id": {exampleID}, "key": {base64.StdEncoding.EncodeToString(pub)}}
	if res, _ := admin.post(page, page+"/installer", install); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("before any reading: %d", res.StatusCode)
	}
	admin.post(page, page+"/lire", url.Values{})
	if _, body := ceo.get(page); !strings.Contains(body, "Liste &lt;test&gt;") || strings.Contains(body, page+"/installer") {
		t.Error("the CEO must see the list, without a button")
	}
	if res, body := admin.post(page, page+"/installer", install); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "signée par une autre clé") {
		t.Errorf("signed by someone else: %d", res.StatusCode)
	}
	if _, err := st.ExtensionByID(t.Context(), exampleID); err == nil {
		t.Fatal("installed in spite of its signature")
	}
	signer = key
	res, _ := admin.post(page, page+"/installer", install)
	if res.StatusCode != http.StatusSeeOther || !strings.HasSuffix(res.Header.Get("Location"), "/approuver") {
		t.Fatalf("install: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if e, err := st.ExtensionByID(t.Context(), exampleID); err != nil || e.Enabled {
		t.Errorf("it must wait for an approval: %v %+v", err, e)
	}
	if _, body := admin.get(page); !strings.Contains(body, "Installée") || strings.Contains(body, "pas signée par cette clé") {
		t.Error("the page does not say it is installed")
	}
}

func TestGitHubToken(t *testing.T) {
	s, st, _, _ := liveServer(t)
	withConsoleSettings(t, s, st)
	withExtensionManager(t, s, st)
	h := handler(t, s)
	admin, ceo := loginAs(t, st, h, "admin1", store.RoleAdmin), loginAs(t, st, h, "ceo1", store.RoleCEO)
	const page, token = cataloguePath, "github_pat_abcdefghijklmnopqrstuvwxyz"

	if res, _ := ceo.post("/", page+"/github", url.Values{"token": {token}}); res.StatusCode != http.StatusForbidden {
		t.Errorf("the CEO saved a token: %d", res.StatusCode)
	}
	if res, _ := admin.post(page, page+"/github", url.Values{"token": {"mot de passe"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("not a token: %d", res.StatusCode)
	}
	if res, _ := admin.post(page, page+"/github", url.Values{"token": {token}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d", res.StatusCode)
	}
	if s.github().Token != token {
		t.Error("the token is not used")
	}
	list, _ := st.Settings(t.Context())
	for _, v := range list {
		if strings.Contains(v.Value+v.Sealed, token) {
			t.Error("stored in clear")
		}
	}
	if _, body := admin.get(page); !strings.Contains(body, "Jeton enregistré") || strings.Contains(body, token) {
		t.Error("the page must say a token is stored, without showing it")
	}
	if res, _ := admin.post(page, page+"/github/effacer", url.Values{}); res.StatusCode != http.StatusSeeOther || s.github().Token != "" {
		t.Errorf("delete: %d", res.StatusCode)
	}
}
