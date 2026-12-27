package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/oidc/oidctest"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/tenant"
)

func TestPortalChangeProvider(t *testing.T) {
	s, st, _, h := liveServer(t)
	s.PortalBox = &secret.Box{Env: strings.Repeat("p", 40)}
	ctx := context.Background()
	boss := &browser{t: t, h: h}
	boss.login("keny", testPassword)
	sso := oidctest.New()
	defer sso.Close()
	boss.post(portalSet, portalSet+"/connexions", url.Values{"id": {"sso"}, "label": {"SSO"}, "issuer": {sso.URL}, "client_id": {"cairn"}, "client_secret": {"first-secret"}})
	get := func() tenant.Provider {
		set, err := st.PortalSettings(ctx)
		if err != nil || len(set.Providers) != 1 {
			t.Fatalf("%+v, %v", set.Providers, err)
		}
		return set.Providers[0]
	}
	const page = portalSet + "/connexions/sso"
	first := get()

	for name, form := range map[string]url.Values{
		"no name": {"label": {""}}, "too long": {"label": {"SSO"}, "recheck": {"13"}}, "not a number": {"label": {"SSO"}, "recheck": {"soon"}},
		"field with a space": {"label": {"SSO"}, "group": {"g"}, "group_claim": {"a b"}},
	} {
		if res, _ := boss.post(portalSet, page, form); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	if res, _ := boss.post(portalSet, portalSet+"/connexions/other", url.Values{"label": {"X"}}); res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown provider: %d", res.StatusCode)
	}
	if p := get(); p.Label != "SSO" || p.Recheck != 0 {
		t.Fatalf("a refused form was saved: %+v", p)
	}

	form := url.Values{"label": {"Mon SSO"}, "follow": {"1"}, "match_email": {"1"}, "group": {" clients "}, "recheck": {"2"}, "issuer": {"https://evil.example"}, "client_id": {"other"}}
	boss.post(portalSet, page, form)
	p := get()
	if p.Label != "Mon SSO" || !p.Follow || !p.MatchEmail || p.Group != "clients" || p.Claim() != "groups" || p.Recheck != 2 || p.GroupSince.IsZero() {
		t.Errorf("not saved: %+v", p)
	}
	if p.Key() != first.Key() || p.ClientID != first.ClientID || p.SealedSecret != first.SealedSecret {
		t.Errorf("who the accounts are changed, or the secret: %+v", p)
	}
	// Same rule, new secret: nobody has to sign in again.
	form.Set("client_secret", "second-secret")
	boss.post(portalSet, page, form)
	next := get()
	if !next.GroupSince.Equal(p.GroupSince) {
		t.Error("the sessions ended for nothing")
	}
	if plain, err := s.PortalBox.Open(next.SealedSecret, next.SecretContext()); err != nil || plain != "second-secret" {
		t.Errorf("new secret: %v", err)
	}
	if _, body := boss.get(portalSet); strings.Contains(body, "second-secret") || !strings.Contains(body, `value="clients"`) {
		t.Error("the page shows the secret, or not the group")
	}
}
