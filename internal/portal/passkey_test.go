package portal

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/oidc/oidctest"
	"github.com/kenyrb974/cairn/internal/passkey"
	"github.com/kenyrb974/cairn/internal/passkey/passkeytest"
	"github.com/kenyrb974/cairn/internal/tenant"
)

var askedOf = regexp.MustCompile(`name="challenge" value="([^"]+)"`)

func (b *bench) where() passkey.Site {
	return passkey.SiteOf(strings.TrimPrefix(b.http.URL, "http://"), b.srv.BehindTLSProxy)
}

func (v *visitor) asked(path string) string {
	v.b.Helper()
	_, body, _ := v.get(path)
	if got := askedOf.FindStringSubmatch(body); got != nil {
		return got[1]
	}
	return ""
}

func (v *visitor) lock(p *passkeytest.Phone, more url.Values) string {
	v.b.Helper()
	c := v.asked(appPath)
	x := p.Create(c, v.b.where())
	f := url.Values{"challenge": {c}, "client": {x.ClientData}, "data": {x.AuthData}}
	for k, l := range more {
		f[k] = l
	}
	_, body, _ := v.post(passkeyPath, f)
	return body
}

func signed(p *passkeytest.Phone, challenge string, site passkey.Site) url.Values {
	x := p.Sign(challenge, site)
	return url.Values{"challenge": {challenge}, "id": {x.ID}, "client": {x.ClientData}, "data": {x.AuthData}, "signature": {x.Signature}, "next": {"/services"}}
}

// open gives where the phone ends up.
func (v *visitor) open(p *passkeytest.Phone) (int, string, string) {
	v.b.Helper()
	v.b.later(time.Minute) // attempts are limited
	return v.do("POST", unlockPath, signed(p, v.asked("/connexion"), v.b.where()), nil)
}

func TestPasskey(t *testing.T) {
	b := newBench(t)
	b.withApp()
	alice, phone := b.as("alice"), passkeytest.New(t)
	if c := b.visitor().asked("/connexion"); c != "" {
		t.Error("offered to a phone nobody set up")
	}
	contains(t, "turning on", alice.lock(phone, nil), "activé", "Activé ici")

	b.later(3 * time.Hour)
	code, body, at := alice.get("/services")
	if code != 200 || at != "/connexion?next=%2Fservices" && !strings.HasPrefix(at, "/connexion") {
		t.Fatalf("the session goes on: %d %s", code, at)
	}
	contains(t, "sign-in", body, `id="app-unlock"`, `<script src="/app/app.js?v=`, "data-auto", `data-credential="`+phone.ID+`"`)
	_, body, _ = alice.get("/connexion")
	lacks(t, "sign-in asked for", body, "data-auto")
	if code, body, at := alice.open(phone); code != 200 || at != "/services" || !strings.Contains(body, "mc-alice") {
		t.Fatalf("opening: %d %s", code, at)
	}

	// Not twice with one answer, nor with that of another phone.
	b.later(3 * time.Hour)
	c := alice.asked("/connexion")
	// In this order: the refusal of the first uses the challenge up.
	for _, x := range []struct {
		name  string
		phone *passkeytest.Phone
	}{{"another phone", passkeytest.New(t)}, {"same challenge again", phone}} {
		if code, _, _ := alice.do("POST", unlockPath, signed(x.phone, c, b.where()), nil); code != 401 {
			t.Errorf("%s: %d", x.name, code)
		}
	}
	if code, _, at := alice.open(phone); code != 200 || at != "/services" {
		t.Errorf("after refusals: %d %s", code, at)
	}

	// Someone else's phone does not open it, even with the right key.
	b.later(time.Minute)
	if code, _, _ := b.visitor().do("POST", unlockPath, signed(phone, "x", b.where()), nil); code != 401 {
		t.Errorf("without the cookie: %d", code)
	}

	// Bob cannot remove it. Alice can, from elsewhere.
	id := b.account("alice").Passkeys[0].ID
	if code, _, _ := b.as("bob").post(passkeyPath+"/retirer", url.Values{"passkey": {id}}); code != 404 || len(b.account("alice").Passkeys) != 1 {
		t.Errorf("removed by someone else: %d", code)
	}
	b.as("alice").post(passkeyPath+"/retirer", url.Values{"passkey": {id}})
	b.later(3 * time.Hour)
	if alice.asked("/connexion") != "" {
		t.Error("offered after its removal")
	}
}

func TestPasskeyNeedsARecentSignIn(t *testing.T) {
	b := newBench(t)
	b.withApp()
	alice, phone := b.as("alice"), passkeytest.New(t)
	b.later(time.Hour)
	_, body, _ := alice.get(appPath)
	contains(t, "page", body, `id="app-lock"`, `name="password"`)
	alice.lock(phone, nil)
	alice.lock(phone, url.Values{"password": {"not the password"}})
	if len(b.account("alice").Passkeys) != 0 {
		t.Fatal("added without the password")
	}
	alice.lock(phone, url.Values{"password": {password}})
	if len(b.account("alice").Passkeys) != 1 {
		t.Fatal("not added with the password")
	}

	// A session opened by the phone is no proof for another key.
	b.later(3 * time.Hour)
	alice.open(phone)
	b.as("alice").post(passkeyPath+"/retirer", url.Values{"passkey": {b.account("alice").Passkeys[0].ID}})
	alice.lock(phone, nil)
	if len(b.account("alice").Passkeys) != 0 {
		t.Error("the phone vouches for itself")
	}
}

func TestPasskeyEndsWithTheSignIn(t *testing.T) {
	b := newBench(t)
	b.withApp()
	ctx := context.Background()
	set := func(change func(*tenant.Settings)) {
		t.Helper()
		x, err := b.st.PortalSettings(ctx)
		b.must(err)
		change(&x)
		b.must(b.st.SavePortalSettings(ctx, x))
	}
	set(func(x *tenant.Settings) { x.Security = true })
	mine, lost := b.as("alice"), b.as("alice")
	one, two := passkeytest.New(t), passkeytest.New(t)
	mine.lock(one, nil)
	lost.lock(two, nil)

	// The other sessions closed, the lost phone does not come back.
	_, body, _ := mine.get("/securite")
	contains(t, "security", body, "Le retirer dans Application mobile")
	mine.post("/securite/sessions", url.Values{"others": {"1"}})
	if l := b.account("alice").Passkeys; len(l) != 1 || l[0].Credential.ID != one.ID {
		t.Fatalf("after closing the others: %+v", l)
	}
	if code, _, _ := lost.open(two); code != 401 {
		t.Errorf("the lost phone: %d", code)
	}

	// A new password: this phone goes on, another stops.
	lost = b.as("alice")
	lost.lock(two, nil)
	const other = "another long password"
	mine.post("/compte/mot-de-passe", url.Values{"current": {password}, "new": {other}, "again": {other}})
	if code, _, _ := lost.open(two); code != 401 {
		t.Errorf("after a new password: %d", code)
	}
	b.later(3 * time.Hour)
	if code, _, at := mine.open(one); code != 200 || at != "/services" {
		t.Errorf("where it was changed: %d %s", code, at)
	}
	_, body, _ = mine.get("/securite")
	contains(t, "security", body, "Face ID, empreinte ou code du téléphone")

	// A password given by the hoster: until a normal sign-in.
	b.must(b.st.SetClientPassword(ctx, "alice", passwordHash(t)))
	if code, _, _ := mine.open(one); code != 401 {
		t.Errorf("after a password given by the hoster: %d", code)
	}
	mine.login("alice@example.net", password)
	b.later(3 * time.Hour)
	if code, _, at := mine.open(one); code != 200 || at != "/services" {
		t.Errorf("after a sign-in: %d %s", code, at)
	}

	// The application is no longer offered.
	set(func(x *tenant.Settings) { x.App = false })
	b.later(3 * time.Hour)
	if code, body, _ := mine.get("/connexion"); code != 200 || strings.Contains(body, "app-unlock") {
		t.Error("offered without the application")
	}
	if code, _, _ := mine.open(one); code != 401 {
		t.Errorf("without the application: %d", code)
	}
}

// Hosters whose customers have no password: the provider is asked again.
func TestPasskeyWithAProvider(t *testing.T) {
	b := newBench(t)
	b.withApp()
	ctx := context.Background()
	p := b.provider(func(*tenant.Provider) {})
	b.must(b.st.AddClientIdentity(ctx, "alice", tenant.Identity{Provider: p.Key(), Subject: "s", Email: "alice@example.net"}))
	b.must(b.st.SetClientPassword(ctx, "alice", ""))
	b.sso.SignIn(oidctest.Person{Subject: "s", Email: "alice@example.net", Verified: true})
	v, phone := b.visitor(), passkeytest.New(t)
	v.get("/connexion/externe/sso")
	b.later(time.Hour)
	_, body, _ := v.get(appPath)
	contains(t, "page, later", body, "/connexion/externe/sso?next=/application", "de nouveau")
	v.get("/connexion/externe/sso?next=/application")
	v.lock(phone, nil)

	b.later(29 * 24 * time.Hour)
	if code, _, at := v.open(phone); code != 200 || at != "/services" {
		t.Fatalf("opening: %d %s", code, at)
	}
	b.later(2 * 24 * time.Hour) // the opening above did not count as a sign-in
	if v.asked("/connexion") != "" {
		t.Error("the provider is never asked again")
	}
	v.get("/connexion/externe/sso")
	b.later(3 * time.Hour)
	if code, _, at := v.open(phone); code != 200 || at != "/services" {
		t.Errorf("after a sign-in there: %d %s", code, at)
	}

	// Asked every few hours, or refusing them: the phone does not get around it.
	b.provider(func(p *tenant.Provider) { p.Recheck = 1 })
	b.later(3 * time.Hour)
	if v.asked("/connexion") != "" {
		t.Error("gets around Recheck")
	}
	v.get("/connexion/externe/sso")
	_, body, _ = v.get(appPath)
	contains(t, "page with Recheck", body, "Pas disponible avec votre façon")
	b.later(time.Minute)
	b.provider(func(p *tenant.Provider) { p.Recheck, p.Group, p.GroupSince = 0, "clients", b.now() })
	b.later(3 * time.Hour)
	if v.asked("/connexion") != "" {
		t.Error("gets around the group")
	}
	v.get("/connexion/externe/sso")
	if l := b.account("alice").Passkeys; len(l) != 0 {
		t.Errorf("kept for someone out of the group: %+v", l)
	}
}
