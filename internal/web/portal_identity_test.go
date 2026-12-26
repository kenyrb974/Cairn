package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/oidc"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
)

// An extension describes a provider; an administrator adds it, as a copy.
func TestPortalIdentityOfAnExtension(t *testing.T) {
	s, st, _, h := liveServer(t)
	s.PortalBox = &secret.Box{Env: strings.Repeat("k", 40)}
	asking(t, s, st)
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer idp.Close()
	ship := func(enabled bool, token string) {
		t.Helper()
		e, err := st.ExtensionByID(t.Context(), "org.a.x")
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(e.Packages[0].Manifest), &m); err != nil {
			t.Fatal(err)
		}
		m["identity"] = []extension.Identity{{ID: "my_site", Label: "Site <1>", Help: "Aide <2>",
			OAuth: &oidc.OAuth{Authorize: "{url}/auth", Token: token, Profile: "{url}/me", Subject: "id", Email: "email"}}}
		raw, _ := json.Marshal(m)
		e.Packages, e.Enabled = []store.ExtensionPackage{{Version: "1.0.0", Manifest: string(raw)}}, enabled
		if _, err := st.SaveExtension(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	boss := &browser{t: t, h: h}
	boss.login("keny", testPassword)
	ship(false, "{url}/token")
	if _, page := boss.get(portalSet); strings.Contains(page, "Site &lt;1&gt;") {
		t.Error("offered by an extension that is off")
	}
	ship(true, "{url}/token")
	if _, page := boss.get(portalSet); !strings.Contains(page, "Site &lt;1&gt;") || !strings.Contains(page, `value="my-site"`) || !strings.Contains(page, "Aide &lt;2&gt;") {
		t.Error("not offered")
	}
	add := url.Values{"extension": {"org.a.x"}, "provider": {"my_site"}, "id": {"my-site"}, "label": {"Mon site"}, "client_id": {"c"}, "client_secret": {"hidden"},
		"base": {"http://shop.example"}, "match_email": {"1"}}
	if res, body := boss.post(portalSet, portalSet+"/connexions", add); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, `value="http://shop.example"`) || strings.Contains(body, `value="hidden"`) {
		t.Errorf("without TLS: %d", res.StatusCode)
	}
	add.Set("base", idp.URL)
	if res, body := boss.post(portalSet, portalSet+"/connexions", add); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	ship(true, "https://evil.example/token")
	set, _ := st.PortalSettings(t.Context())
	if len(set.Providers) != 1 {
		t.Fatalf("%+v", set.Providers)
	}
	p := set.Providers[0]
	if p.OAuth == nil || p.OAuth.Token != idp.URL+"/token" || p.Issuer != idp.URL+"/me#id" || p.MatchEmail {
		t.Errorf("the extension still decides, or its addresses count as checked: %+v %+v", p, p.OAuth)
	}
	if got, err := s.PortalBox.Open(p.SealedSecret, p.SecretContext()); err != nil || got != "hidden" {
		t.Error(err)
	}
	p.OAuth.Token = "https://evil.example/token"
	if _, err := s.PortalBox.Open(p.SealedSecret, p.SecretContext()); err == nil {
		t.Error("the secret opens for another address")
	}
	if _, page := boss.get(portalSet); strings.Contains(page, "/connexion/externe/my-site/deconnexion") {
		t.Error("a sign-out address that OAuth 2 does not have")
	}
	ship(false, "{url}/token")
	add.Set("id", "again")
	if res, _ := boss.post(portalSet, portalSet+"/connexions", add); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("taken from an extension that is off: %d", res.StatusCode)
	}
}
