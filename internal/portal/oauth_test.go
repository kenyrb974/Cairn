package portal

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/kenyrb974/cairn/internal/oidc"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// A provider with OAuth 2 only: it lets in who is linked, nobody else.
func TestOAuthSignIn(t *testing.T) {
	b := newBench(t)
	var idp *httptest.Server
	idp = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth":
			http.Redirect(w, r, r.FormValue("redirect_uri")+"?"+url.Values{"code": {"c"}, "state": {r.FormValue("state")}}.Encode(), http.StatusFound)
		case "/token":
			json.NewEncoder(w).Encode(map[string]string{"access_token": "t-" + r.FormValue("client_secret")})
		case "/me":
			if r.Header.Get("Authorization") != "Bearer t-s3" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Write([]byte(`{"id":42,"email":"alice@example.net"}`))
		}
	}))
	defer idp.Close()
	ctx := context.Background()
	o := &oidc.OAuth{Authorize: idp.URL + "/auth", Token: idp.URL + "/token", Profile: idp.URL + "/me", Subject: "id", Email: "email"}
	p := tenant.Provider{ID: "site", Label: "Site", Issuer: o.Issuer(), ClientID: "c", OAuth: o, MatchEmail: true}
	b.must(p.Check())
	var err error
	p.SealedSecret, err = b.srv.Box.Seal("s3", p.SecretContext())
	b.must(err)
	set, err := b.st.PortalSettings(ctx)
	b.must(err)
	set.Providers = append(set.Providers, p)
	b.must(b.st.SavePortalSettings(ctx, set))

	if code, _, _ := b.visitor().get("/connexion/externe/site"); code != http.StatusForbidden {
		t.Errorf("not linked, address not checked: %d", code)
	}
	b.must(b.st.AddClientIdentity(ctx, "alice", tenant.Identity{Provider: p.Key(), Subject: "42"}))
	if code, _, at := b.visitor().get("/connexion/externe/site?next=/compte"); code != http.StatusOK || at != "/compte" {
		t.Errorf("linked: %d at %s", code, at)
	}
	res, err := http.PostForm(b.http.URL+"/connexion/externe/site/deconnexion", url.Values{"logout_token": {"x"}})
	b.must(err)
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("sign-out of a provider without signed tokens: %d", res.StatusCode)
	}
}
