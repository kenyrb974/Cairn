package portal

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/oidc/oidctest"
	"github.com/kenyrb974/cairn/internal/tenant"
)

func (b *bench) provider(change func(*tenant.Provider)) tenant.Provider {
	b.Helper()
	set, err := b.st.PortalSettings(context.Background())
	b.must(err)
	change(&set.Providers[0])
	b.must(set.Providers[0].Check())
	b.must(b.st.SavePortalSettings(context.Background(), set))
	return set.Providers[0]
}

func TestFollowsProvider(t *testing.T) {
	ctx := context.Background()
	const at = "alice@example.net"
	for name, c := range map[string]struct {
		off         bool
		linked      string // address the provider had when it was linked
		who         oidctest.Person
		name, email string
	}{
		"name and address":           {linked: at, who: oidctest.Person{Email: "New@Example.net", Name: "Alice New", Verified: true}, name: "Alice New", email: "new@example.net"},
		"switched off":               {off: true, linked: at, who: oidctest.Person{Email: "new@example.net", Name: "Alice New", Verified: true}, email: at},
		"not verified":               {linked: at, who: oidctest.Person{Email: "new@example.net", Name: "Alice New"}, name: "Alice New", email: at},
		"a personal address, linked": {linked: "alice@home.example", who: oidctest.Person{Email: "a@home.example", Name: "Alice New", Verified: true}, name: "Alice New", email: at},
		"address of Bob":             {linked: at, who: oidctest.Person{Email: "bob@example.net", Name: "Alice New", Verified: true}, name: "Alice New", email: at},
		"nothing said":               {linked: at, email: at},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			before, err := b.st.ClientByID(ctx, "alice")
			b.must(err)
			p := b.provider(func(p *tenant.Provider) { p.Follow = !c.off })
			b.must(b.st.AddClientIdentity(ctx, "alice", tenant.Identity{Provider: p.Key(), Subject: "s", Email: c.linked}))
			c.who.Subject = "s"
			b.sso.SignIn(c.who)
			if _, _, at := b.visitor().get("/connexion/externe/sso?next=/compte"); at != "/compte" {
				t.Fatalf("not signed in: %s", at)
			}
			acc, err := b.st.ClientByID(ctx, "alice")
			b.must(err)
			if c.name == "" {
				c.name = before.Name
			}
			if acc.Name != c.name || acc.Email != c.email {
				t.Errorf("%s <%s>, want %s <%s>", acc.Name, acc.Email, c.name, c.email)
			}
		})
	}
}

func TestSiteFollows(t *testing.T) {
	b := newBench(t)
	s := b.site()
	set, err := b.st.PortalSettings(context.Background())
	b.must(err)
	set.Providers[1].Follow = true
	b.must(b.st.SavePortalSettings(context.Background(), set))
	s.who = person("3", "eve@example.net")
	b.visitor().get("/connexion/externe/site")
	s.who = person("3", "new@example.net")
	if _, body, _ := b.visitor().get("/connexion/externe/site?next=/compte"); !strings.Contains(body, "new@example.net") {
		t.Error("the address did not follow the site")
	}
}

func TestProviderGroup(t *testing.T) {
	ctx := context.Background()
	b := newBench(t)
	p := b.provider(func(*tenant.Provider) {})
	b.must(b.st.AddClientIdentity(ctx, "alice", tenant.Identity{Provider: p.Key(), Subject: "s", Email: "alice@example.net"}))
	b.sso.SignIn(oidctest.Person{Subject: "s", Email: "alice@example.net", Verified: true})
	var groups any
	b.sso.Change = func(_, claims map[string]any) {
		if groups != nil {
			claims["groups"] = groups
		}
	}
	enter := func() *visitor {
		v := b.visitor()
		v.get("/connexion/externe/sso")
		return v
	}
	early, alice := enter(), b.as("alice")
	if !early.in() {
		t.Fatal("no rule yet")
	}
	b.later(time.Minute)
	b.provider(func(p *tenant.Provider) { p.Group, p.GroupSince = "clients", b.now() })
	if early.in() {
		t.Error("a session older than the rule goes on")
	}
	for name, g := range map[string]any{"none told": nil, "another": []string{"staff"}, "close to it": []string{"clients-old"}, "not a list": 3} {
		groups = g
		code, body, _ := b.visitor().get("/connexion/externe/sso")
		if code != 403 || !strings.Contains(body, "pas le droit") {
			t.Errorf("%s: %d", name, code)
		}
	}
	groups = []string{"staff", "clients"}
	in := enter()
	if !in.in() {
		t.Fatal("a member is refused")
	}
	// Seen out of the group from another browser: the first session ends.
	groups = []string{"staff"}
	enter()
	if in.in() {
		t.Error("the session outlives the group")
	}
	if !alice.in() {
		t.Error("the session by password ended")
	}
}

func TestProviderAskedAgain(t *testing.T) {
	ctx := context.Background()
	b := newBench(t)
	p := b.provider(func(p *tenant.Provider) { p.Recheck = 1 })
	b.must(b.st.AddClientIdentity(ctx, "alice", tenant.Identity{Provider: p.Key(), Subject: "s"}))
	b.sso.SignIn(oidctest.Person{Subject: "s", Email: "alice@example.net", Verified: true})
	v, alice := b.visitor(), b.as("alice")
	v.get("/connexion/externe/sso")
	b.later(59 * time.Minute)
	if !v.in() || !alice.in() {
		t.Fatal("too early")
	}
	b.later(time.Minute)
	if v.in() {
		t.Error("never asked again")
	}
	if !alice.in() {
		t.Error("the session by password ended")
	}
}
