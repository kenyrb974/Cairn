package portal

import (
	"context"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/action"
	"github.com/kenyrb974/cairn/internal/oidc/oidctest"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/totp"
)

var (
	secretField    = regexp.MustCompile(`<code class="secret">([^<]+)</code>`)
	challengeField = regexp.MustCompile(`name="challenge" value="([^"]+)"`)
)

func (b *bench) code(key string) string {
	b.Helper()
	c, err := totp.Code(strings.ReplaceAll(key, " ", ""), b.now())
	b.must(err)
	return c
}

// secured turns the second factor of an account on, and gives its key and
// recovery codes.
func (v *visitor) secured() (key string, codes []string) {
	v.b.Helper()
	_, body, _ := v.get("/compte/2fa")
	f := secretField.FindStringSubmatch(body)
	if f == nil || !strings.Contains(body, "<svg") {
		v.b.Fatalf("no key shown: %s", body)
	}
	code, body, _ := v.post("/compte/2fa/activer", url.Values{"code": {v.b.code(f[1])}, "password": {password}})
	shown := secretField.FindStringSubmatch(body)
	if code != 200 || shown == nil {
		v.b.Fatalf("turning on: %d %s", code, body)
	}
	return f[1], strings.Fields(shown[1])
}

func (v *visitor) challenge(name string) string {
	v.b.Helper()
	code, body, _ := v.login(name+"@example.net", password)
	f := challengeField.FindStringSubmatch(body)
	if code != 200 || f == nil {
		v.b.Fatalf("no code asked: %d %s", code, body)
	}
	return f[1]
}

func (v *visitor) answer(challenge, code string) (int, string) {
	v.b.Helper()
	n, body, _ := v.do("POST", "/connexion/code", url.Values{"challenge": {challenge}, "code": {code}}, nil)
	return n, body
}

func TestSecondFactor(t *testing.T) {
	b := newBench(t)
	alice, elsewhere, bob := b.as("alice"), b.as("alice"), b.as("bob")
	for name, form := range map[string]url.Values{"wrong code": {"code": {"000000"}, "password": {password}}, "wrong password": {"password": {"x"}}} {
		if name == "wrong password" {
			_, body, _ := alice.get("/compte/2fa")
			form.Set("code", b.code(secretField.FindStringSubmatch(body)[1]))
		}
		if code, _, _ := alice.post("/compte/2fa/activer", form); code != 422 {
			t.Errorf("%s: %d", name, code)
		}
	}
	key, codes := alice.secured()
	if len(codes) != recoveryCount || !alice.in() || elsewhere.in() || !bob.in() {
		t.Fatalf("%d codes; this session stays, the others of the account end", len(codes))
	}
	acc, err := b.st.ClientByID(context.Background(), "alice")
	b.must(err)
	if strings.Contains(acc.TOTPSecret, strings.ReplaceAll(key, " ", "")) || !secret.Sealed(acc.TOTPSecret) || strings.Contains(strings.Join(acc.RecoveryCodes, " "), codes[0]) {
		t.Error("the store holds the secret or the codes in clear")
	}

	// The password alone opens nothing, and the code that turned it on is spent.
	v := b.visitor()
	ch := v.challenge("alice")
	if v.in() {
		t.Fatal("in without a code")
	}
	if code, _ := v.answer(ch, b.code(key)); code != 401 {
		t.Errorf("code used twice: %d", code)
	}
	b.later(time.Minute)
	if code, body := v.answer(ch, b.code(key)); code != 200 || !v.in() {
		t.Errorf("right code: %d %s", code, body)
	}
	if code, _ := b.visitor().answer(ch, b.code(key)); code != 401 {
		t.Errorf("challenge used twice: %d", code)
	}

	// A recovery code works once.
	v = b.visitor()
	if code, body := v.answer(v.challenge("alice"), strings.ToUpper(codes[0])); code != 200 || !strings.Contains(body, "Il vous en reste 9") {
		t.Errorf("recovery code: %d", code)
	}
	v = b.visitor()
	if code, _ := v.answer(v.challenge("alice"), codes[0]); code != 401 {
		t.Errorf("recovery code twice: %d", code)
	}
	if code, _ := v.answer(v.challenge("alice"), " "); code != 401 {
		t.Errorf("empty code: %d", code)
	}

	// Five tries, then the password again; and it does not last.
	ch = v.challenge("alice")
	for range challengeMisses {
		v.answer(ch, "nope")
	}
	if code, body := v.answer(ch, codes[1]); code != 401 || !strings.Contains(body, "reprenez depuis le mot de passe") {
		t.Errorf("sixth try: %d", code)
	}
	ch = v.challenge("alice")
	b.later(challengeTTL + time.Second)
	if code, _ := v.answer(ch, codes[1]); code != 401 {
		t.Errorf("late: %d", code)
	}
	ch = v.challenge("alice")
	b.must(b.st.SetClientPassword(context.Background(), "alice", "changed"))
	if code, _ := v.answer(ch, codes[1]); code != 401 || v.in() {
		t.Errorf("password changed in between: %d", code)
	}
}

func TestSecondFactorChanges(t *testing.T) {
	b := newBench(t)
	alice := b.as("alice")
	key, codes := alice.secured()
	b.later(time.Minute)
	for _, path := range []string{"/compte/2fa/codes", "/compte/2fa/retirer"} {
		for _, f := range []url.Values{{"password": {password}, "code": {"123"}}, {"password": {"wrong"}, "code": {codes[5]}}, {"password": {password}}} {
			if code, _, _ := alice.post(path, f); code != 422 {
				t.Errorf("%s with %v: %d", path, f, code)
			}
		}
	}
	_, body, _ := alice.post("/compte/2fa/codes", url.Values{"password": {password}, "code": {b.code(key)}})
	fresh := strings.Fields(secretField.FindStringSubmatch(body)[1])
	if code, _, _ := alice.post("/compte/2fa/retirer", url.Values{"password": {password}, "code": {codes[1]}}); code != 422 {
		t.Errorf("an old recovery code still works: %d", code)
	}
	// The new codes did not make the last code of the app usable again.
	if code, _, _ := alice.post("/compte/2fa/retirer", url.Values{"password": {password}, "code": {b.code(key)}}); code != 422 {
		t.Errorf("code replayed: %d", code)
	}
	if code, _, _ := alice.post("/compte/mot-de-passe", url.Values{"current": {password}, "new": {password + "2"}, "again": {password + "2"}}); code != 200 || !alice.in() {
		t.Errorf("changing the password with a second factor: %d", code)
	}
	if code, _, _ := alice.post("/compte/2fa/retirer", url.Values{"password": {password + "2"}, "code": {fresh[0]}}); code != 200 || !alice.in() {
		t.Errorf("turning off: %d", code)
	}
	v := b.visitor()
	if v.login("alice@example.net", password+"2"); !v.in() {
		t.Error("the password is not enough again")
	}
}

// Without the key shared with the console, it is not offered and no key
// is made; an account that has it still opens with a recovery code.
func TestSecondFactorWithoutKey(t *testing.T) {
	b := newBench(t)
	_, codes := b.as("alice").secured()
	file := filepath.Join(t.TempDir(), "portal.key")
	b.srv.Box = &secret.Box{Path: file}
	b.restart(b.st)
	bob := b.as("bob")
	_, body, at := bob.get("/compte/2fa")
	if contains(t, "bob", body, "pas encore disponible"); at != "/compte" {
		t.Errorf("offered: %s", at)
	}
	if b.srv.Box.Ready() == nil {
		t.Error("the portal made a key")
	}
	v := b.visitor()
	if code, _ := v.answer(v.challenge("alice"), codes[0]); code != 200 || !v.in() {
		t.Errorf("recovery code without the key: %d", code)
	}
}

// What a customer did to the end is not reported as interrupted at the next
// start of Cairn.
func TestFinishedActionsAreClosed(t *testing.T) {
	b := newBench(t)
	b.as("alice").secured()
	open, err := action.CloseInterrupted(context.Background(), b.st, b.start)
	b.must(err)
	for _, e := range open {
		t.Errorf("%s reported as interrupted", e.Action)
	}
}

// Required by the hoster: a session opened by password sees only the page
// that turns it on, one that was open already included.
func TestSecondFactorRequired(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	alice := b.as("alice")
	secure := b.as("bob")
	_, codes := secure.secured()
	set, err := b.st.PortalSettings(ctx)
	b.must(err)
	set.SecondFactor = true
	b.must(b.st.SavePortalSettings(ctx, set))

	for _, path := range []string{"/", "/services", "/compte", "/collaborateurs", "/notifications"} {
		if code, body, at := alice.get(path); code != 200 || at != factorURL || strings.Contains(body, `href="/services"`) {
			t.Errorf("%s: %d at %s", path, code, at)
		}
	}
	for _, path := range []string{"/compte/jetons", "/collaborateurs", "/compte/mot-de-passe", "/compte/2fa/codes", "/compte/2fa/retirer"} {
		if code, _, _ := alice.post(path, url.Values{}); code != 403 {
			t.Errorf("%s: %d", path, code)
		}
	}
	if !secure.in() {
		t.Error("an account that has it is stopped")
	}
	b.later(time.Minute)
	if code, _, _ := secure.post("/compte/2fa/retirer", url.Values{"password": {password}, "code": {codes[0]}}); code != 403 {
		t.Errorf("removed although required: %d", code)
	}
	if _, body, _ := secure.get("/compte"); strings.Contains(body, "/compte/2fa/retirer") {
		t.Error("offers to remove it")
	}
	alice.secured()
	if !alice.in() {
		t.Error("still stopped once it is on")
	}
}

// The key went missing: closed, not open.
func TestSecondFactorRequiredWithoutKey(t *testing.T) {
	b := newBench(t)
	set, err := b.st.PortalSettings(context.Background())
	b.must(err)
	set.SecondFactor = true
	b.must(b.st.SavePortalSettings(context.Background(), set))
	b.srv.Box = &secret.Box{Path: filepath.Join(t.TempDir(), "portal.key")}
	b.restart(b.st)
	v := b.visitor()
	if code, _, _ := v.login("alice@example.net", password); code != 503 || v.in() {
		t.Errorf("%d", code)
	}
}

// An external sign-in has its own rules, as long as it is what opened the
// session.
func TestSecondFactorRequiredExternal(t *testing.T) {
	b, ctx := newBench(t), context.Background()
	b.sso.SignIn(oidctest.Person{Subject: "s", Email: "alice@example.net", Verified: true})
	set, err := b.st.PortalSettings(ctx)
	b.must(err)
	set.SecondFactor = true
	b.must(b.st.SavePortalSettings(ctx, set))
	b.must(b.st.AddClientIdentity(ctx, "alice", tenant.Identity{Provider: set.Providers[0].Key(), Subject: "s"}))
	v := b.visitor()
	if v.get("/connexion/externe/sso"); !v.in() {
		t.Fatal("stopped after an external sign-in")
	}
	// Unlinked from inside, the session goes on as one of the password.
	if v.post("/compte/externe/sso/retirer", nil); v.in() {
		t.Error("still open once unlinked")
	}
}
