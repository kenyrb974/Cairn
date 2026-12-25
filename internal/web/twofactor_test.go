package web

import (
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/internal/totp"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time       { return c.t }
func (c *clock) tick(d time.Duration) { c.t = c.t.Add(d) }

func totpServer(t *testing.T) (*Server, *memory.Store, *clock, http.Handler) {
	t.Helper()
	s, st := demoServer(t)
	c := &clock{t: demoNow}
	s.Now = c.now
	s.loginLimiter = newLimiter(100, 100) // the tests log in many times from one address
	addUser(t, st, "keny", store.RoleAdmin)
	addUser(t, st, "compta", store.RoleBilling)
	return s, st, c, handler(t, s)
}

var (
	secretRe    = regexp.MustCompile(`<code class="secret">([A-Z2-7 ]+)</code>`)
	codesRe     = regexp.MustCompile(`<code class="secret">([a-z2-9 -]+)</code>`)
	challengeRe = regexp.MustCompile(`name="challenge" value="([^"]+)"`)
)

// enable turns 2FA on for the logged-in browser and returns the secret
// and the recovery codes.
func enable(t *testing.T, b *browser, c *clock) (string, []string) {
	t.Helper()
	_, page := b.get("/compte/2fa")
	if !strings.Contains(page, "<svg") || !strings.Contains(page, "<path") {
		t.Fatal("no QR code on the setup page")
	}
	m := secretRe.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("no secret on the setup page")
	}
	secret := strings.ReplaceAll(m[1], " ", "")
	code, _ := totp.Code(secret, c.now())
	res, _ := b.post("/compte/2fa", "/compte/2fa/activer", url.Values{"code": {code}, "password": {"wrong password!!"}})
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("enable with a wrong password: %d", res.StatusCode)
	}
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	res, _ = b.post("/compte/2fa", "/compte/2fa/activer", url.Values{"code": {wrong}, "password": {testPassword}})
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("enable with a wrong code: %d", res.StatusCode)
	}
	res, _ = b.post("/compte/2fa", "/compte/2fa/activer", url.Values{"code": {code}, "password": {testPassword}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/compte" {
		t.Fatalf("enable: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	_, acct := b.get("/compte")
	cm := codesRe.FindStringSubmatch(acct)
	if cm == nil || !strings.Contains(acct, "Active") {
		t.Fatal("the recovery codes are not shown once 2FA is on")
	}
	codes := strings.Fields(cm[1])
	if len(codes) != recoveryCount {
		t.Fatalf("%d recovery codes", len(codes))
	}
	if _, again := b.get("/compte"); codesRe.MatchString(again) {
		t.Error("the recovery codes are shown twice")
	}
	return secret, codes
}

// password posts the first step and returns the challenge, if any.
func password(t *testing.T, b *browser, name string) string {
	t.Helper()
	res, page := b.do(http.MethodPost, "/connexion", url.Values{"name": {name}, "password": {testPassword}, "next": {"/facturation/services"}})
	if res.StatusCode != http.StatusOK || b.cookie != "" {
		t.Fatalf("password step with 2FA: %d, cookie %q", res.StatusCode, b.cookie)
	}
	m := challengeRe.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("no code form after the password")
	}
	return m[1]
}

func TestTwoFactorLogin(t *testing.T) {
	_, st, c, h := totpServer(t)
	keny := &browser{t: t, h: h}
	keny.login("keny", testPassword)
	other := &browser{t: t, h: h}
	other.login("keny", testPassword)

	c.tick(123456 * time.Nanosecond) // a real clock is finer than MongoDB
	secret, codes := enable(t, keny, c)
	if res, _ := other.get("/"); res.StatusCode != http.StatusSeeOther {
		t.Error("a session opened before 2FA stays open")
	}
	if res, _ := keny.get("/"); res.StatusCode != http.StatusOK {
		t.Error("the session that turned 2FA on was closed")
	}
	u, _ := st.UserByName(context.Background(), "keny")
	if !u.HasTOTP() || len(u.RecoveryCodes) != recoveryCount || u.RecoveryCodes[0] == codes[0] {
		t.Fatal("the store does not hold 2FA, or holds the recovery codes in clear")
	}

	if !u.TOTPSince.Equal(u.TOTPSince.Truncate(time.Millisecond)) {
		t.Error("TOTPSince is finer than what MongoDB keeps: the session would close at once")
	}

	// The code used to turn 2FA on cannot open a session.
	b := &browser{t: t, h: h}
	ch := password(t, b, "keny")
	code, _ := totp.Code(secret, c.now())
	res, _ := b.do(http.MethodPost, "/connexion/code", url.Values{"challenge": {ch}, "code": {code}})
	if res.StatusCode != http.StatusUnauthorized || b.cookie != "" {
		t.Fatalf("replayed code: %d", res.StatusCode)
	}
	c.tick(30 * time.Second)
	code, _ = totp.Code(secret, c.now())
	res, _ = b.do(http.MethodPost, "/connexion/code", url.Values{"challenge": {ch}, "code": {code[:3] + " " + code[3:]}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/facturation/services" || b.cookie == "" {
		t.Fatalf("good code: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if res, _ := b.do(http.MethodPost, "/connexion/code", url.Values{"challenge": {ch}, "code": {code}}); res.StatusCode != http.StatusUnauthorized {
		t.Error("a challenge can be used twice")
	}

	// Same code, other browser, same time step: refused.
	b2 := &browser{t: t, h: h}
	ch = password(t, b2, "keny")
	if res, _ := b2.do(http.MethodPost, "/connexion/code", url.Values{"challenge": {ch}, "code": {code}}); res.StatusCode != http.StatusUnauthorized {
		t.Error("one code opened two sessions")
	}

	// A recovery code works once, typed in capitals with spaces.
	typed := strings.ToUpper(strings.Replace(codes[3], "-", " ", 1))
	res, _ = b2.do(http.MethodPost, "/connexion/code", url.Values{"challenge": {ch}, "code": {typed}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("recovery code: %d", res.StatusCode)
	}
	if _, page := b2.get("/facturation/services"); !strings.Contains(page, "il t&#39;en reste 9") {
		t.Error("no warning after a recovery code")
	}
	b3 := &browser{t: t, h: h}
	ch = password(t, b3, "keny")
	if res, _ := b3.do(http.MethodPost, "/connexion/code", url.Values{"challenge": {ch}, "code": {codes[3]}}); res.StatusCode != http.StatusUnauthorized {
		t.Error("a recovery code works twice")
	}

	// Wrong codes end the challenge.
	for i := 1; i < challengeMisses; i++ {
		b3.do(http.MethodPost, "/connexion/code", url.Values{"challenge": {ch}, "code": {"999999"}})
	}
	c.tick(30 * time.Second)
	code, _ = totp.Code(secret, c.now())
	if res, page := b3.do(http.MethodPost, "/connexion/code", url.Values{"challenge": {ch}, "code": {code}}); res.StatusCode != http.StatusUnauthorized || !strings.Contains(page, "reprends depuis le mot de passe") {
		t.Errorf("challenge after %d wrong codes: %d", challengeMisses, res.StatusCode)
	}

	// The challenge expires.
	ch = password(t, b3, "keny")
	c.tick(challengeTTL + time.Second)
	code, _ = totp.Code(secret, c.now())
	if res, _ := b3.do(http.MethodPost, "/connexion/code", url.Values{"challenge": {ch}, "code": {code}}); res.StatusCode != http.StatusUnauthorized {
		t.Error("an expired challenge still works")
	}

	events, _ := st.ListAudit(context.Background(), store.AuditFilter{})
	var on, viaRecovery bool
	for _, e := range events {
		on = on || (e.Action == "user.2fa.on" && e.Step == store.StepDone)
		viaRecovery = viaRecovery || (e.Action == "login" && strings.Contains(e.Detail, "code de secours"))
	}
	if !on || !viaRecovery {
		t.Error("2FA events are missing from the audit log")
	}
}

func TestTwoFactorOffAndNewCodes(t *testing.T) {
	_, st, c, h := totpServer(t)
	compta := &browser{t: t, h: h}
	compta.login("compta", testPassword)
	secret, old := enable(t, compta, c)

	// New recovery codes: password and a current code.
	c.tick(30 * time.Second)
	code, _ := totp.Code(secret, c.now())
	if res, _ := compta.post("/compte", "/compte/2fa/codes", url.Values{"password": {testPassword}, "code": {"123"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("new codes with a bad code: %d", res.StatusCode)
	}
	if res, _ := compta.post("/compte", "/compte/2fa/codes", url.Values{"password": {testPassword}, "code": {code}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("new codes: %d", res.StatusCode)
	}
	_, page := compta.get("/compte")
	if m := codesRe.FindStringSubmatch(page); m == nil || strings.Contains(m[1], old[0]) {
		t.Fatal("new recovery codes not shown")
	}
	u, _ := st.UserByName(context.Background(), "compta")
	if u.RecoveryCodes[0] == store.HashRecoveryCode(old[0]) {
		t.Error("the old recovery codes still work")
	}

	// An administrator removes it (lost phone).
	keny := &browser{t: t, h: h}
	keny.login("keny", testPassword)
	if _, list := keny.get("/systeme/comptes"); !strings.Contains(list, "/systeme/comptes/compta/2fa/retirer") {
		t.Fatal("no button to remove 2FA from another account")
	}
	if res, _ := keny.post("/systeme/comptes", "/systeme/comptes/compta/2fa/retirer", url.Values{}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("admin removes 2FA: %d", res.StatusCode)
	}
	if res, _ := compta.get("/"); res.StatusCode != http.StatusSeeOther {
		t.Error("the account's sessions stay open after the admin removed 2FA")
	}
	compta.login("compta", testPassword) // password only again

	// The user turns it on, then off.
	secret, _ = enable(t, compta, c)
	c.tick(30 * time.Second)
	code, _ = totp.Code(secret, c.now())
	if res, _ := compta.post("/compte", "/compte/2fa/desactiver", url.Values{"password": {testPassword}, "code": {code}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("disable: %d", res.StatusCode)
	}
	if u, _ := st.UserByName(context.Background(), "compta"); u.HasTOTP() || len(u.RecoveryCodes) > 0 {
		t.Error("2FA still on after disabling")
	}
	if res, _ := compta.get("/"); res.StatusCode != http.StatusOK {
		t.Error("disabling 2FA closed the current session")
	}
}

func TestRequireTwoFactor(t *testing.T) {
	s, _, c, _ := totpServer(t)
	s.RequireTOTP = true
	h := handler(t, s)
	b := &browser{t: t, h: h}
	b.login("compta", testPassword)
	res, _ := b.get("/facturation/services")
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/compte/2fa" {
		t.Fatalf("required 2FA: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if res, _ := b.do(http.MethodPost, "/facturation/import", url.Values{}); res.StatusCode != http.StatusForbidden {
		t.Errorf("action without 2FA: %d", res.StatusCode)
	}
	if _, page := b.get("/compte"); !strings.Contains(page, "Cette console l'exige") {
		t.Error("Mon compte does not say 2FA is required")
	}
	enable(t, b, c)
	if res, _ := b.get("/facturation/services"); res.StatusCode != http.StatusOK {
		t.Errorf("after enabling: %d", res.StatusCode)
	}
	if _, page := b.get("/compte"); strings.Contains(page, `formaction="/compte/2fa/desactiver"`) {
		t.Error("2FA can be turned off while the console requires it")
	}
}

// The two-factor pages exist in English too, and an account that must
// turn 2FA on can still switch language.
// The database alone gives no second factor away, whoever turned it on.
func TestTwoFactorSecretIsSealed(t *testing.T) {
	ctx := context.Background()
	s, st, c, h := totpServer(t)
	s.AccountBox = &secret.Box{Path: filepath.Join(t.TempDir(), "cairn.key")}
	kept := func(name string) store.User {
		u, err := st.UserByName(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	signIn := func(name, code string) int {
		b := &browser{t: t, h: h}
		res, _ := b.do(http.MethodPost, "/connexion/code", url.Values{"challenge": {password(t, b, name)}, "code": {code}})
		return res.StatusCode
	}

	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	plain, codes := enable(t, b, c)
	if u := kept("keny"); !secret.Sealed(u.TOTPSecret) || strings.Contains(u.TOTPSecret, plain) {
		t.Fatalf("kept as %q", u.TOTPSecret)
	}

	// From an earlier Cairn: in clear, sealed at the next start, codes unchanged.
	old, since := totp.NewSecret(), c.now()
	if err := st.SetTOTP(ctx, "compta", old, &since, nil); err != nil {
		t.Fatal(err)
	}
	c.tick(time.Minute)
	code, _ := totp.Code(old, c.now())
	if got := signIn("compta", code); got != http.StatusSeeOther {
		t.Fatalf("secret in clear: %d", got)
	}
	mine := kept("keny").TOTPSecret
	if err := s.SealAccounts(ctx); err != nil {
		t.Fatal(err)
	}
	if u := kept("compta"); !secret.Sealed(u.TOTPSecret) || kept("keny").TOTPSecret != mine {
		t.Fatalf("after sealing: %q", u.TOTPSecret)
	}
	if got := signIn("compta", code); got != http.StatusUnauthorized {
		t.Errorf("sealing lets a code be used twice: %d", got)
	}
	c.tick(time.Minute)
	for name, sec := range map[string]string{"compta": old, "keny": plain} {
		code, _ := totp.Code(sec, c.now())
		if got := signIn(name, code); got != http.StatusSeeOther {
			t.Errorf("%s, sealed: %d", name, got)
		}
	}

	// Copied onto another account, or without its key, it opens nothing.
	c.tick(time.Minute)
	code, _ = totp.Code(plain, c.now())
	if err := st.SetTOTP(ctx, "compta", mine, &since, nil); err != nil {
		t.Fatal(err)
	}
	if got := signIn("compta", code); got != http.StatusUnauthorized {
		t.Errorf("secret of another account: %d", got)
	}
	s.AccountBox = &secret.Box{Path: filepath.Join(t.TempDir(), "other.key")}
	if got := signIn("keny", code); got != http.StatusUnauthorized {
		t.Errorf("without the key: %d", got)
	}
	if got := signIn("keny", codes[0]); got != http.StatusSeeOther {
		t.Errorf("recovery code without the key: %d", got)
	}

	// No key can be written: nothing is turned on, and nothing is lost.
	s.AccountBox = &secret.Box{Path: filepath.Join(t.TempDir(), "missing", "cairn.key")}
	if err := st.SetTOTP(ctx, "compta", old, &since, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.SealAccounts(ctx); err == nil || kept("compta").TOTPSecret != old {
		t.Errorf("sealing without a key: %v, %q", err, kept("compta").TOTPSecret)
	}
}

func TestTwoFactorEnglish(t *testing.T) {
	s, _, c, h := totpServer(t)
	s.Lang, s.RequireTOTP = "en", true
	french := func(page, body string) {
		t.Helper()
		for _, line := range strings.Split(tagRe.ReplaceAllString(body, "\n"), "\n") {
			if line = strings.TrimSpace(line); line != "" && isFrench(line) {
				t.Errorf("%s: French left: %q", page, line)
			}
		}
	}
	keny := &browser{t: t, h: h}
	if res, _ := keny.get("/langue/fr?next=/connexion"); res.Header.Get("Location") != "/connexion" || len(res.Cookies()) != 1 {
		t.Errorf("language link of the sign-in page: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	keny.login("keny", testPassword)
	if res, _ := keny.get("/langue/fr?next=/compte/2fa"); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/compte/2fa" || len(res.Cookies()) != 1 {
		t.Errorf("language link while 2FA is required: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	_, setup := keny.get("/compte/2fa")
	french("setup", setup)
	if !strings.Contains(setup, "Turn on two-factor login") || !strings.Contains(setup, "<svg") {
		t.Error("setup page not in English, or without its QR code")
	}
	_, refused := keny.post("/compte/2fa", "/compte/2fa/activer", url.Values{"code": {"000000"}, "password": {"wrong password!!"}})
	french("refused setup", refused)
	if !strings.Contains(refused, "Wrong password.") || !strings.Contains(refused, "/langue/fr?next=%2fcompte%2f2fa\"") {
		t.Error("refused setup: message not in English, or the language link leaves the page")
	}
	_, codes := enable(t, keny, c)
	_, acct := keny.get("/compte")
	french("account", acct)
	_, users := keny.get("/systeme/comptes")
	french("accounts", users)

	b := &browser{t: t, h: h}
	_, form := b.do(http.MethodPost, "/connexion", url.Values{"name": {"keny"}, "password": {testPassword}})
	french("code form", form)
	ch := challengeRe.FindStringSubmatch(form)[1]
	_, wrong := b.do(http.MethodPost, "/connexion/code", url.Values{"challenge": {ch}, "code": {"nope"}})
	french("wrong code", wrong)
	b.do(http.MethodPost, "/connexion/code", url.Values{"challenge": {ch}, "code": {codes[0]}})
	_, home := b.get("/")
	french("after a recovery code", home)
	if !strings.Contains(home, "Signed in with a recovery code: 9 left.") {
		t.Error("recovery code message not in English")
	}
	_, journal := b.get("/systeme/journal")
	french("audit log", journal)
}
