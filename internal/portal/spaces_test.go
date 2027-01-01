package portal

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/oidc/oidctest"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// An invitation or a token is made for the space the form was shown for, even
// when another tab opened another one since.
func TestFormsKeepTheirSpace(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	b.must(b.st.CreateClientAccess(ctx, tenant.Access{ID: "both", Account: "alice", Customer: ref("clientxcms", "2").String(), Rights: tenant.OwnerRights(), CreatedAt: b.now().Add(time.Second)}))
	alice := b.as("alice")
	_, body, _ := alice.get("/collaborateurs")
	contains(t, "form", body, `name="espace" value="access-alice"`)
	alice.post("/espace", url.Values{"access": {"both"}})
	invite := url.Values{"email": {"dan@example.net"}, "scope": {"all"}, "section": {"services"}, "days": {"0"}}
	token := url.Values{"name": {"bot"}, "days": {"30"}, "section": {"services"}}
	for path, form := range map[string]url.Values{"/collaborateurs": invite, "/compte/jetons": token} {
		for _, space := range []string{"access-alice", ""} {
			form := cloned(form)
			form.Set("espace", space)
			if code, body, _ := alice.post(path, form); code != 409 || !strings.Contains(body, "dans un autre onglet") {
				t.Errorf("%s for %q: %d", path, space, code)
			}
		}
		form.Set("espace", "both")
		if code, _, _ := alice.post(path, form); code != 200 {
			t.Errorf("%s for the space on screen: %d", path, code)
		}
	}
	if list, _ := b.st.TokensOfAccess(ctx, "access-alice"); len(list) != 0 {
		t.Errorf("tokens of the other space: %d", len(list))
	}
	if list, _ := b.st.TokensOfAccess(ctx, "both"); len(list) != 1 {
		t.Errorf("tokens: %d", len(list))
	}
}

// Sessions closed by the second factor stay closed when it is removed.
func TestClosedSessionsStayClosed(t *testing.T) {
	b := newBench(t)
	old, alice := b.as("alice"), b.as("alice")
	_, codes := alice.secured()
	if code, body, _ := alice.post("/compte/2fa/retirer", url.Values{"password": {password}, "code": {codes[0]}}); code != 200 || !strings.Contains(body, "retirée") {
		t.Fatalf("not removed: %d", code)
	}
	if old.in() {
		t.Error("an old session opens again")
	}
	if !alice.in() {
		t.Error("the one asking is closed")
	}
}

// Without a password, a session ends with the external sign-in that opened it.
// One that another sign-in opened goes on.
func TestUnlinkWithoutPassword(t *testing.T) {
	b, ctx := newBench(t), context.Background()
	set, err := b.st.PortalSettings(ctx)
	b.must(err)
	other := set.Providers[0]
	other.ID, other.Label = "autre", "Autre"
	other.Issuer = "https://other.example.net"
	set.Providers, set.SecondFactor = append(set.Providers, other), true
	b.must(b.st.SavePortalSettings(ctx, set))
	b.must(b.st.CreateClient(ctx, tenant.Account{ID: "nopw", Email: "nopw@example.net", Name: "N", CreatedAt: b.now()}))
	b.must(b.st.CreateClientAccess(ctx, tenant.Access{ID: "access-nopw", Account: "nopw", Customer: ref("clientxcms", "1").String(), Rights: tenant.OwnerRights(), CreatedAt: b.now()}))
	b.must(b.st.AddClientIdentity(ctx, "nopw", tenant.Identity{Provider: set.Providers[0].Key(), Subject: "s"}))
	b.must(b.st.AddClientIdentity(ctx, "nopw", tenant.Identity{Provider: other.Key(), Subject: "s2"}))
	b.sso.SignIn(oidctest.Person{Subject: "s", Email: "nopw@example.net", Verified: true})
	v := b.visitor()
	if v.get("/connexion/externe/sso"); !v.in() {
		t.Fatal("not signed in")
	}
	if v.post("/compte/externe/autre/retirer", nil); !v.in() {
		t.Error("closed though its own sign-in is still linked")
	}
	b.must(b.st.AddClientIdentity(ctx, "nopw", tenant.Identity{Provider: other.Key(), Subject: "s2"}))
	if _, _, at := v.post("/compte/externe/sso/retirer", nil); at != "/connexion" || v.in() {
		t.Errorf("still open, at %s", at)
	}
}
