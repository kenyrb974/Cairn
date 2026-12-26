package web

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/oidc/oidctest"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/internal/totp"
)

const teamHome = "https://cairn.test"

type team struct {
	*testing.T
	s    *Server
	st   *memory.Store
	h    http.Handler
	idp  *oidctest.Provider
	boss *browser
}

// newTeam is a console with a provider that nobody has linked yet.
func newTeam(t *testing.T) *team {
	s, st, _, h := liveServer(t)
	withConsoleSettings(t, s, st)
	s.loginLimiter = newLimiter(1000, 1000)
	idp := oidctest.New()
	t.Cleanup(idp.Close)
	idp.Now = s.Now
	x := &team{t, s, st, h, idp, &browser{t: t, h: h}}
	ctx := context.Background()
	if err := s.Settings.SaveSignInURL(ctx, teamHome, 0, "keny"); err != nil {
		t.Fatal(err)
	}
	p := settings.SignInProvider{ID: "sso", Label: "Mon SSO", Issuer: idp.URL, ClientID: oidctest.ClientID, ClientSecret: oidctest.ClientSecret}
	if err := s.Settings.AddProvider(ctx, p, 1, "keny"); err != nil {
		t.Fatal(err)
	}
	x.boss.login("keny", testPassword)
	return x
}

// travel goes to the provider and gives the way back.
func (x *team) travel(to string) string {
	x.Helper()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Get(to)
	if err != nil {
		x.Fatal(err)
	}
	res.Body.Close()
	back := res.Header.Get("Location")
	if !strings.HasPrefix(back, teamHome+"/connexion/externe/sso/retour?") {
		x.Fatalf("the provider sends back to %q (%d)", back, res.StatusCode)
	}
	return strings.TrimPrefix(back, teamHome)
}

func stateCookie(res *http.Response) string {
	for _, c := range res.Cookies() {
		if c.Name == externalCookie && c.MaxAge > 0 {
			return c.Value
		}
	}
	return ""
}

// come opens the return address as a browser would: coming from another
// site, it holds back the session cookie, which is Strict.
func (x *team) come(b *browser, path, cookie string) (*http.Response, string) {
	req := httptest.NewRequest(http.MethodGet, "http://cairn.test"+path, nil)
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: externalCookie, Value: cookie})
	}
	rec := httptest.NewRecorder()
	x.h.ServeHTTP(rec, req)
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			b.cookie = c.Value
			if c.SameSite != http.SameSiteStrictMode || !c.HttpOnly {
				x.Error("the session cookie is weaker after an external sign-in")
			}
		}
	}
	return rec.Result(), rec.Body.String()
}

func (x *team) signIn(b *browser, who oidctest.Person) (*http.Response, string) {
	x.Helper()
	x.idp.SignIn(who)
	res, _ := b.get("/connexion/externe/sso?next=/infra/nodes")
	if res.StatusCode != http.StatusSeeOther {
		x.Fatalf("departure: %d", res.StatusCode)
	}
	return x.come(b, x.travel(res.Header.Get("Location")), stateCookie(res))
}

var onwardRe = regexp.MustCompile(`href="(http://127[^"]+)"`)

func (x *team) link(b *browser, who oidctest.Person) string {
	x.Helper()
	x.idp.SignIn(who)
	res, body := b.post("/compte", "/compte/externe/lier", url.Values{"id": {"sso"}, "password": {testPassword}})
	m := onwardRe.FindStringSubmatch(body)
	if res.StatusCode != http.StatusOK || m == nil {
		x.Fatalf("link: %d", res.StatusCode)
	}
	other := &browser{t: x.T, h: x.h}
	x.come(other, x.travel(html.UnescapeString(m[1])), stateCookie(res))
	if other.cookie != "" {
		x.Error("linking opened a session")
	}
	_, body = b.get("/compte")
	return body
}

var (
	ops      = oidctest.Person{Subject: "s-ops", Email: "ops@example.net", Name: "Ops", Verified: true}
	stranger = oidctest.Person{Subject: "s-else", Email: "keny@example.net", Name: "keny", Verified: true}
)

func TestExternalSignIn(t *testing.T) {
	x := newTeam(t)
	ctx := context.Background()
	b := &browser{t: t, h: x.h}
	if _, body := b.get("/connexion"); !strings.Contains(body, teamHome+"/connexion/externe/sso?next=%2F") || !strings.Contains(body, `name="password"`) {
		t.Error("the login page lacks the provider or the password")
	}

	// Being known by the provider opens nothing, whatever the name or address.
	for _, who := range []oidctest.Person{ops, stranger} {
		if res, body := x.signIn(b, who); res.StatusCode != http.StatusForbidden || b.cookie != "" || !strings.Contains(body, "Aucun compte Cairn") {
			t.Fatalf("not linked: %d, cookie %q", res.StatusCode, b.cookie)
		}
	}
	if list, _ := x.st.ListUsers(ctx); len(list) != 3 {
		t.Errorf("an account was created: %d", len(list))
	}

	member := &browser{t: t, h: x.h}
	member.login("ops", testPassword)
	if body := x.link(member, ops); !strings.Contains(body, "Connexion externe liée") || !strings.Contains(body, "ops@example.net") {
		t.Fatal("not linked")
	}
	res, body := x.signIn(b, ops)
	if res.StatusCode != http.StatusOK || b.cookie == "" || !strings.Contains(body, `content="0;url=/infra/nodes"`) {
		t.Fatalf("linked: %d", res.StatusCode)
	}
	// The roles of the account, no more.
	for path, want := range map[string]int{"/infra/nodes": 200, "/facturation/clients": 403, signInPath: 403, "/systeme/comptes": 403} {
		if res, _ := b.get(path); res.StatusCode != want {
			t.Errorf("%s: %d, want %d", path, res.StatusCode, want)
		}
	}

	// One identity serves one account.
	compta := &browser{t: t, h: x.h}
	compta.login("compta", testPassword)
	if body := x.link(compta, ops); !strings.Contains(body, "sert déjà") {
		t.Error("an identity was linked to two accounts")
	}

	// A disabled account stays out.
	if _, body := x.boss.get("/systeme/comptes"); !strings.Contains(body, "Retirer la connexion externe") {
		t.Error("the team page does not show the external sign-in")
	}
	x.boss.post("/systeme/comptes", "/systeme/comptes/ops/desactiver", url.Values{})
	b.cookie = ""
	if res, _ := x.signIn(b, ops); res.StatusCode != http.StatusForbidden || b.cookie != "" {
		t.Errorf("disabled account: %d", res.StatusCode)
	}
	log := auditText(t, x.st)
	for _, want := range []string{"user.external.on", "connexion externe sso"} {
		if !strings.Contains(log, want) {
			t.Errorf("audit log without %q", want)
		}
	}
	if strings.Contains(log, oidctest.ClientSecret) {
		t.Error("the audit log holds the secret")
	}
}

func TestExternalKeepsSecondFactor(t *testing.T) {
	x := newTeam(t)
	ctx := context.Background()
	member := &browser{t: t, h: x.h}
	member.login("ops", testPassword)
	x.link(member, ops)
	secret, since := totp.NewSecret(), x.s.Now()
	if err := x.st.SetTOTP(ctx, "ops", secret, &since, []string{store.HashRecoveryCode("aaaaa-bbbbb")}); err != nil {
		t.Fatal(err)
	}
	b := &browser{t: t, h: x.h}
	challenge := func() string {
		_, body := x.signIn(b, ops)
		m := regexp.MustCompile(`name="challenge" value="([^"]+)"`).FindStringSubmatch(body)
		if m == nil || b.cookie != "" {
			t.Fatal("the second factor was skipped")
		}
		return m[1]
	}
	id := challenge()
	if res, _ := b.do(http.MethodPost, "/connexion/code", url.Values{"challenge": {id}, "code": {"000000"}}); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong code: %d", res.StatusCode)
	}
	if res, _ := b.do(http.MethodPost, "/connexion/code", url.Values{"challenge": {id}, "code": {"aaaaa-bbbbb"}}); res.StatusCode != http.StatusSeeOther || b.cookie == "" {
		t.Errorf("right code: %d", res.StatusCode)
	}

	// A provider removed meanwhile opens nothing more, and its sessions end.
	b2 := &browser{t: t, h: x.h, cookie: b.cookie}
	b.cookie = ""
	id = challenge()
	x.boss.post(signInPath, signInPath+"/fournisseurs/sso/retirer", url.Values{"version": {"2"}})
	if res, _ := b2.get("/infra/nodes"); res.StatusCode != http.StatusSeeOther {
		t.Errorf("session of a removed provider: %d", res.StatusCode)
	}
	if res, _ := b.do(http.MethodPost, "/connexion/code", url.Values{"challenge": {id}, "code": {"aaaaa-bbbbb"}}); res.StatusCode != http.StatusUnauthorized || b.cookie != "" {
		t.Errorf("code after the removal: %d", res.StatusCode)
	}
	if res, _ := x.boss.get("/"); res.StatusCode != http.StatusOK {
		t.Error("the removal closed a session opened with a password")
	}
}

func TestExternalReturnIsBound(t *testing.T) {
	x := newTeam(t)
	member := &browser{t: t, h: x.h}
	member.login("ops", testPassword)
	x.link(member, ops)
	x.idp.SignIn(ops)
	b := &browser{t: t, h: x.h}
	leave := func() (string, string) {
		res, _ := b.get("/connexion/externe/sso")
		return x.travel(res.Header.Get("Location")), stateCookie(res)
	}
	refused := func(name, path, cookie string) {
		t.Helper()
		if res, _ := x.come(b, path, cookie); res.StatusCode < 400 || b.cookie != "" {
			t.Errorf("%s: %d, cookie %q", name, res.StatusCode, b.cookie)
		}
	}
	back, cookie := leave()
	refused("no cookie", back, "")
	_, other := leave()
	refused("cookie of another departure", back, other)
	refused("other provider", strings.Replace(back, "/sso/", "/autre/", 1), cookie)
	back, cookie = leave()
	if res, _ := x.come(b, back, cookie); res.StatusCode != http.StatusOK || b.cookie == "" {
		t.Fatalf("good return: %d", res.StatusCode)
	}
	b.cookie = ""
	refused("used twice", back, cookie)
	back, cookie = leave()
	now := x.s.Now()
	x.s.Now = func() time.Time { return now.Add(externalTTL + time.Second) }
	refused("too late", back, cookie)
	x.s.Now = func() time.Time { return now }
	x.idp.Change = func(_, c map[string]any) { c["aud"] = "another-app" }
	back, cookie = leave()
	refused("token of another application", back, cookie)
	x.idp.Change = nil
	if res, _ := b.get("/connexion/externe/sso?next=//evil.example"); res.StatusCode != http.StatusSeeOther {
		t.Fatal(res.StatusCode)
	} else if _, body := x.come(b, x.travel(res.Header.Get("Location")), stateCookie(res)); !strings.Contains(body, `content="0;url=/"`) {
		t.Error("the return leads outside Cairn")
	}
}

func TestLinkingIsGuarded(t *testing.T) {
	x := newTeam(t)
	ctx := context.Background()
	linked := func() int { u, _ := x.st.UserByName(ctx, "ops"); return len(u.Identities) }
	b := &browser{t: t, h: x.h}
	b.login("ops", testPassword)
	x.idp.SignIn(stranger)
	form := func(password string) url.Values { return url.Values{"id": {"sso"}, "password": {password}} }
	if res, body := b.post("/compte", "/compte/externe/lier", form("wrong password!")); res.StatusCode != 422 || strings.Contains(body, x.idp.URL) {
		t.Errorf("wrong password: %d", res.StatusCode)
	}
	if res, _ := b.do(http.MethodPost, "/compte/externe/lier", form(testPassword)); res.StatusCode != http.StatusForbidden {
		t.Errorf("no CSRF token: %d", res.StatusCode)
	}
	// The session is closed while its holder is at the provider.
	res, body := b.post("/compte", "/compte/externe/lier", form(testPassword))
	back := x.travel(html.UnescapeString(onwardRe.FindStringSubmatch(body)[1]))
	b.post("/", "/deconnexion", url.Values{})
	if res, _ := x.come(b, back, stateCookie(res)); res.StatusCode != http.StatusForbidden || linked() != 0 {
		t.Errorf("closed session: %d, %d linked", res.StatusCode, linked())
	}

	b.login("ops", testPassword)
	x.link(b, ops)
	second := &browser{t: t, h: x.h}
	x.signIn(second, ops)
	b.post("/compte", "/compte/externe/retirer", url.Values{"issuer": {x.idp.URL}})
	if res, _ := second.get("/infra/nodes"); linked() != 0 || res.StatusCode != http.StatusSeeOther {
		t.Errorf("after unlinking: %d linked, other session %d", linked(), res.StatusCode)
	}
	if res, _ := b.get("/compte"); res.StatusCode != http.StatusOK {
		t.Error("unlinking closed the session that asked")
	}

	x.link(b, ops)
	x.boss.post("/systeme/comptes", "/systeme/comptes/ops/externe/retirer", url.Values{})
	if res, _ := b.get("/compte"); linked() != 0 || res.StatusCode != http.StatusSeeOther {
		t.Errorf("removed by an administrator: %d linked, session %d", linked(), res.StatusCode)
	}
}

// The provider is down: everyone still gets in with a password, the
// administrator can still remove it.
func TestProviderDownLocksNobodyOut(t *testing.T) {
	x := newTeam(t)
	member := &browser{t: t, h: x.h}
	member.login("ops", testPassword)
	x.link(member, ops)
	x.idp.Close()
	x.s.external.client.Now = func() time.Time { return x.s.Now().Add(2 * time.Hour) } // nothing left in memory
	b := &browser{t: t, h: x.h}
	if res, body := b.get("/connexion/externe/sso"); res.StatusCode != http.StatusBadGateway || !strings.Contains(body, `name="password"`) || !strings.Contains(body, "avec ton mot de passe") {
		t.Errorf("departure: %d", res.StatusCode)
	}
	b.login("ops", testPassword)
	b.cookie = ""
	b.login("keny", testPassword)
	if res, _ := b.get(signInPath); res.StatusCode != http.StatusOK {
		t.Errorf("settings: %d", res.StatusCode)
	}
	b.post(signInPath, signInPath+"/fournisseurs/sso/retirer", url.Values{"version": {"2"}})
	if len(x.s.signIn().Providers) != 0 {
		t.Error("the provider cannot be removed")
	}
	if _, body := b.get("/connexion"); strings.Contains(body, "Mon SSO") {
		t.Error("a removed provider is still offered")
	}
}

func TestSignInSettings(t *testing.T) {
	s, st, b := settingsBrowser(t)
	var logs strings.Builder
	s.Logf = func(f string, a ...any) { fmt.Fprintf(&logs, f, a...) }
	idp := oidctest.New()
	defer idp.Close()
	add := signInPath + "/fournisseurs"
	good := func(k, v string) url.Values {
		out := url.Values{"id": {"sso"}, "label": {"Mon SSO"}, "issuer": {idp.URL}, "client_id": {"cairn"}, "client_secret": {"very-secret-value"},
			"version": {fmt.Sprint(s.Settings.State().SignInMeta.Version)}}
		if k != "" {
			out.Set(k, v)
		}
		return out
	}
	if res, _ := b.post(signInPath, add, good("", "")); res.StatusCode != 422 {
		t.Errorf("before the address: %d", res.StatusCode)
	}
	for _, addr := range []string{"http://cairn.example.com", "https://cairn.example.com/x", "javascript:alert(1)"} {
		if res, _ := b.post(signInPath, signInPath, url.Values{"url": {addr}, "version": {"0"}}); res.StatusCode != 422 {
			t.Errorf("address %s: %d", addr, res.StatusCode)
		}
	}
	b.post(signInPath, signInPath, url.Values{"url": {teamHome + "/"}, "version": {"0"}})
	for name, c := range map[string]struct {
		form url.Values
		want string
	}{
		"name":      {good("id", "../x"), "Nom court"},
		"http":      {good("issuer", "http://sso.example.com"), "https://"},
		"no secret": {good("client_secret", " "), "Il manque"},
		"no answer": {good("issuer", "http://127.0.0.1:1"), "Aucune réponse"},
		"not OIDC":  {good("issuer", idp.URL+"/other"), "OpenID Connect : vérifie-la"},
		"issuer":    {good("issuer", idp.URL+"/"), "barre oblique"},
	} {
		res, body := b.post(signInPath, add, c.form)
		if res.StatusCode != 422 || !strings.Contains(html.UnescapeString(body), c.want) || strings.Contains(body, "very-secret-value") {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	b.post(signInPath, add, good("", ""))
	if p, ok := s.signIn().Provider("sso"); !ok || p.ClientSecret != "very-secret-value" {
		t.Fatalf("not added: %+v", s.signIn())
	}
	list, _ := st.Settings(context.Background())
	raw, _ := json.Marshal(list)
	_, page := b.get(signInPath)
	for where, text := range map[string]string{"store": string(raw), "page": page, "log": logs.String(), "audit": auditText(t, st)} {
		if strings.Contains(text, "very-secret-value") {
			t.Errorf("secret in clear: %s", where)
		}
	}
	if !strings.Contains(page, teamHome+"/connexion/externe/sso/retour") {
		t.Error("the page lacks the return address")
	}
	if res, _ := b.post(signInPath, signInPath, url.Values{"url": {""}, "version": {"2"}}); res.StatusCode != 422 {
		t.Errorf("address removed under a provider: %d", res.StatusCode)
	}
	b.post(signInPath, add+"/sso/retirer", url.Values{"version": {"1"}}) // out of date
	if len(s.signIn().Providers) != 1 {
		t.Error("a stale form was accepted")
	}
}

// The provider signs out what it opened, a pending second factor included,
// and never a session opened with the password.
func TestProviderLogout(t *testing.T) {
	x := newTeam(t)
	keny := oidctest.Person{Subject: "s-keny", Email: "keny@example.net", Name: "Keny", Verified: true}
	x.link(x.boss, keny)
	from := func(session string) *browser {
		b := &browser{t: t, h: x.h}
		keny.Session = session
		x.signIn(b, keny)
		return b
	}
	in := func(b *browser) bool {
		res, _ := b.get("/compte")
		return res.StatusCode == http.StatusOK
	}
	say := func(token string, want int) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "http://cairn.test/connexion/externe/sso/deconnexion", strings.NewReader(url.Values{"logout_token": {token}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		x.h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("answer %d, want %d", w.Code, want)
		}
	}
	pc, phone := from("pc"), from("phone")
	if !in(pc) || !in(phone) {
		t.Fatal("not signed in")
	}
	say("garbage", 400)
	say(x.idp.Logout("s-keny", "", func(_, c map[string]any) { c["iss"] = "https://evil.example" }), 400)
	if !in(pc) {
		t.Error("a refused token signed someone out")
	}
	say(x.idp.Logout("", "pc", nil), 200)
	if in(pc) || !in(phone) {
		t.Error("one session: not exactly that one")
	}
	id := x.s.challenges.create("keny", "stamp", "/", proof{x.idp.URL, "s-keny", "phone"}, x.s.Now())
	say(x.idp.Logout("s-keny", "", nil), 200)
	if _, ok := x.s.challenges.get(id, x.s.Now()); ok || in(phone) {
		t.Error("something is left of the person")
	}
	if !in(x.boss) {
		t.Error("the password session ended too")
	}
}
