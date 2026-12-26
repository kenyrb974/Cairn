package portal

import (
	"context"
	"net/url"
	"testing"

	"github.com/kenyrb974/cairn/internal/oidc/oidctest"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// The provider signs out what it opened, and nothing else.
func TestProviderLogout(t *testing.T) {
	ctx := context.Background()
	for name, inMemory := range map[string]bool{"stored": false, "in memory": true} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			if inMemory {
				st := &oldRights{Store: b.st}
				st.fail(tenant.ErrNoSessions)
				b.restart(st)
			}
			set, err := b.st.PortalSettings(ctx)
			b.must(err)
			set.PublicURL = b.http.URL // it changed with the restart
			b.must(b.st.SavePortalSettings(ctx, set))
			for _, who := range []string{"alice", "bob"} {
				b.must(b.st.AddClientIdentity(ctx, who, tenant.Identity{Provider: set.Providers[0].Key(), Subject: "s-" + who}))
			}
			from := func(who, session string) *visitor {
				b.sso.SignIn(oidctest.Person{Subject: "s-" + who, Email: who + "@example.net", Verified: true, Session: session})
				v := b.visitor()
				v.get("/connexion/externe/sso")
				if !v.in() {
					t.Fatal("not signed in")
				}
				return v
			}
			// No origin and no cookie: a server calls, not a browser.
			say := func(token string, want int) {
				t.Helper()
				code, _, _ := b.visitor().do("POST", "/connexion/externe/sso/deconnexion", url.Values{"logout_token": {token}}, nil)
				if code != want {
					t.Errorf("answer %d, want %d", code, want)
				}
			}
			state := func(when string, v *visitor, want bool) {
				t.Helper()
				if v.in() != want {
					t.Errorf("%s: signed in is %v", when, !want)
				}
			}
			pc, phone, old, bob, byPassword := from("alice", "pc"), from("alice", "phone"), from("alice", ""), from("bob", "bob"), b.as("alice")

			say("garbage", 400)
			say(b.sso.Logout("s-alice", "", func(_, c map[string]any) { c["aud"] = "x" }), 400)
			state("refused token", pc, true)

			say(b.sso.Logout("", "pc", nil), 200)
			state("one session", pc, false)
			state("one session, the other device", phone, true)
			state("one session, without id", old, true)

			say(b.sso.Logout("s-alice", "elsewhere", nil), 200)
			state("both named, without id", old, false)
			state("both named, other id", phone, true)

			say(b.sso.Logout("s-alice", "", nil), 200)
			say(b.sso.Logout("s-alice", "", nil), 200) // nobody left: still a success
			say(b.sso.Logout("s-unknown", "", nil), 200)
			state("everywhere", phone, false)
			state("everywhere, the other customer", bob, true)
			state("everywhere, the password session", byPassword, true)
		})
	}
}

func TestProviderLogoutAddress(t *testing.T) {
	b := newBench(t)
	if code, _, _ := b.visitor().do("POST", "/connexion/externe/autre/deconnexion", url.Values{}, nil); code != 404 {
		t.Errorf("unknown provider: %d", code)
	}
	set, err := b.st.PortalSettings(context.Background())
	b.must(err)
	set.Open = false
	b.must(b.st.SavePortalSettings(context.Background(), set))
	if code, _, _ := b.visitor().do("POST", "/connexion/externe/sso/deconnexion", url.Values{"logout_token": {b.sso.Logout("s", "", nil)}}, nil); code != 200 {
		t.Errorf("closed portal: %d", code)
	}
}
