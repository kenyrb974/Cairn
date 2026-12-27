package portal

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/tenant"
)

const siteKey = "a-key-drawn-by-the-console-for-tests"

// site is a hoster's site on which someone is signed in.
type site struct {
	b    *bench
	http *httptest.Server
	who  map[string]any // what it says of them, without the state
	link string         // the last one it got
}

func (b *bench) site() *site {
	s := &site{b: b}
	s.http = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, answer := s.ask(siteKey, r.URL.Query().Get("state"))
		if s.link = answer["url"]; s.link == "" {
			http.Error(w, "refused", http.StatusTeapot)
			return
		}
		http.Redirect(w, r, s.link, http.StatusSeeOther)
	}))
	b.Cleanup(s.http.Close)
	p := tenant.Provider{ID: "site", Kind: tenant.KindSite, Label: "Mon site", Issuer: s.http.URL + "/connexion", Billing: "clientxcms:main"}
	b.must(p.Check())
	var err error
	p.SealedSecret, err = b.srv.Box.Seal(siteKey, p.SecretContext())
	b.must(err)
	set, err := b.st.PortalSettings(context.Background())
	b.must(err)
	set.Providers = append(set.Providers, p)
	b.must(b.st.SavePortalSettings(context.Background(), set))
	return s
}

func person(id, email string) map[string]any {
	return map[string]any{"customer_id": id, "email": email, "email_verified": true, "name": "Eve Site"}
}

func (s *site) ask(key, state string) (int, map[string]string) {
	s.b.Helper()
	body := map[string]any{"state": state}
	for k, v := range s.who {
		body[k] = v
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequest("POST", s.b.http.URL+"/connexion/externe/site/lien", strings.NewReader(string(raw)))
	s.b.must(err)
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := http.DefaultClient.Do(req)
	s.b.must(err)
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	answer := map[string]string{}
	json.Unmarshal(out, &answer)
	return res.StatusCode, answer
}

// leave starts a sign-in and stops at the door of the site.
func (v *visitor) leave() (state string) {
	v.b.Helper()
	v.c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	defer func() { v.c.CheckRedirect = nil }()
	req, _ := http.NewRequest("GET", v.b.http.URL+"/connexion/externe/site", nil)
	res, err := v.c.Do(req)
	v.b.must(err)
	res.Body.Close()
	u, err := url.Parse(res.Header.Get("Location"))
	v.b.must(err)
	if state = u.Query().Get("state"); state == "" {
		v.b.Fatalf("no state in %s", u)
	}
	return state
}

func TestSiteSignIn(t *testing.T) {
	b := newBench(t)
	s := b.site()
	s.who = person("3", "eve@example.net")
	for range 2 { // creates, then finds
		if code, body, at := b.visitor().get("/connexion/externe/site?next=/compte"); code != 200 || at != "/compte" || !strings.Contains(body, "eve@example.net") {
			t.Fatalf("Eve: %d at %s", code, at)
		}
	}
	// The number decides, not the address, which may have changed since.
	acc, err := b.st.ClientByEmail(context.Background(), "eve@example.net")
	b.must(err)
	s.who = person("3", "new@example.net")
	v := b.visitor()
	if _, body, _ := v.get("/connexion/externe/site?next=/compte"); !strings.Contains(body, "eve@example.net") {
		t.Error("another address, another account")
	}
	// An access the hoster removed does not come back.
	list, err := b.st.AccessesOfClient(context.Background(), acc.ID)
	b.must(err)
	if len(list) != 1 || list[0].Customer != "clientxcms:main:3" || !list[0].Owner {
		t.Fatalf("accesses: %+v", list)
	}
	b.must(b.st.RevokeClientAccess(context.Background(), list[0].ID, b.now()))
	if _, body, _ := b.visitor().get("/connexion/externe/site"); !strings.Contains(body, "Aucun accès") {
		t.Error("a removed access came back")
	}
	// The session ends with the site.
	set, _ := b.st.PortalSettings(context.Background())
	set.Providers = nil
	b.must(b.st.SavePortalSettings(context.Background(), set))
	if _, _, at := v.get("/compte"); at != "/connexion" {
		t.Error("the session outlives the site")
	}
}

func TestSiteRefusals(t *testing.T) {
	b := newBench(t)
	s := b.site()
	s.who = person("999", "nobody@example.net")
	if code, body, _ := b.visitor().get("/connexion/externe/site"); code != 403 || !strings.Contains(body, "pas encore prêt") {
		t.Errorf("customer unknown to Cairn: %d", code)
	}
	// Alice has an account already: it is not taken over.
	s.who = person("1", "alice@example.net")
	if code, body, _ := b.visitor().get("/connexion/externe/site"); code != 403 || !strings.Contains(body, "Compte à lier") {
		t.Errorf("existing account: %d", code)
	}
	// Linked from inside, it opens.
	alice := b.as("alice")
	_, body, _ := alice.get("/compte")
	if _, body, _ = alice.get(regexp.MustCompile(`/compte/externe/site\?cle=[0-9a-f]+`).FindString(body)); !strings.Contains(body, "Connexion externe liée") {
		t.Fatalf("link: %s", body)
	}
	if code, body, _ := b.visitor().get("/connexion/externe/site?next=/services"); code != 200 || !strings.Contains(body, "mc-alice") {
		t.Errorf("linked: %d", code)
	}

	state := b.visitor().leave()
	for name, c := range map[string]struct {
		key, state string
		who        map[string]any
		want       int
	}{
		"wrong key":         {"x", state, person("3", "eve@example.net"), 401},
		"no key":            {"", state, person("3", "eve@example.net"), 401},
		"unknown state":     {siteKey, "x", person("3", "eve@example.net"), 409},
		"no number":         {siteKey, state, person("", "eve@example.net"), 422},
		"another system":    {siteKey, state, person("3:x", "eve@example.net"), 422},
		"number not string": {siteKey, state, map[string]any{"customer_id": 3}, 400},
		"no address":        {siteKey, state, person("3", ""), 422},
		"address to verify": {siteKey, state, map[string]any{"customer_id": "3", "email": "eve@example.net"}, 403},
	} {
		s.who = c.who
		if code, answer := s.ask(c.key, c.state); code != c.want || answer["url"] != "" {
			t.Errorf("%s: %d, want %d", name, code, c.want)
		}
	}
	// None of them used the state up, and it serves once.
	s.who = person("3", "eve@example.net")
	if code, _ := s.ask(siteKey, state); code != 200 {
		t.Errorf("good request: %d", code)
	}
	if code, _ := s.ask(siteKey, state); code != 409 {
		t.Errorf("second link for one state: %d", code)
	}
	// An OpenID Connect provider has no such door.
	if code, _, _ := b.visitor().do("POST", "/connexion/externe/sso/lien", nil, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+siteKey) }); code != 401 {
		t.Errorf("OpenID Connect provider: %d", code)
	}
}

// The link opens one browser, once, for a minute.
func TestSiteLink(t *testing.T) {
	b := newBench(t)
	s := b.site()
	s.who = person("3", "eve@example.net")
	link := func(v *visitor) string {
		_, answer := s.ask(siteKey, v.leave())
		return answer["url"]
	}
	signedIn := func(v *visitor) bool {
		_, _, at := v.get("/compte")
		return at == "/compte"
	}
	eve, other := b.visitor(), b.visitor()
	l := link(eve)
	if code, _, _ := other.get(l); code != 400 || signedIn(other) {
		t.Errorf("link in another browser: %d", code)
	}
	if code, _, _ := eve.get(l); code != 200 || !signedIn(eve) {
		t.Errorf("own link: %d", code)
	}
	if code, _, _ := eve.get(l); code != 400 {
		t.Errorf("link used twice: %d", code)
	}
	late := b.visitor()
	l = link(late)
	b.later(61 * time.Second)
	if code, _, _ := late.get(l); code != 400 || signedIn(late) {
		t.Errorf("link after a minute: %d", code)
	}
	// Whoever has the state, but not the code the site gave, gets nothing.
	curious := b.visitor()
	state := curious.leave()
	s.ask(siteKey, state)
	for _, q := range []string{"&code=x", ""} {
		if code, _, _ := curious.get("/connexion/externe/site/retour?state=" + state + q); code != 400 || signedIn(curious) {
			t.Errorf("guessed code %q: %d", q, code)
		}
	}
	// No code at all, before the site answered.
	curious = b.visitor()
	if code, _, _ := curious.get("/connexion/externe/site/retour?state=" + curious.leave() + "&code=x"); code != 400 {
		t.Errorf("no ticket: %d", code)
	}
}

// A site that moves keeps its accounts, only when an administrator said so.
func TestSiteMoves(t *testing.T) {
	b, ctx := newBench(t), context.Background()
	s := b.site()
	s.who = person("3", "eve@example.net")
	eve := b.visitor()
	if code, _, _ := eve.get("/connexion/externe/site?next=/compte"); code != 200 {
		t.Fatalf("Eve: %d", code)
	}
	put := func(change func(*tenant.Provider)) {
		set, err := b.st.PortalSettings(ctx)
		b.must(err)
		p := &set.Providers[slices.IndexFunc(set.Providers, func(p tenant.Provider) bool { return p.ID == "site" })]
		change(p)
		p.SealedSecret, err = b.srv.Box.Seal(siteKey, p.SecretContext())
		b.must(err)
		b.must(b.st.SavePortalSettings(ctx, set))
	}
	first := s.http.URL + "/connexion"
	// Removed, then added at another address: not known to be the same site.
	put(func(p *tenant.Provider) { p.Issuer = s.http.URL + "/client/connexion" })
	code, body, _ := b.visitor().get("/connexion/externe/site")
	if code != 403 || !strings.Contains(body, "Contactez-nous") || strings.Contains(body, "mot de passe,") {
		t.Errorf("another address opens an account, or asks for a password there is not: %d", code)
	}
	put(func(p *tenant.Provider) { p.Issuer = first })
	for _, to := range []string{"/client/connexion", "/encore"} { // twice: the first address stays
		put(func(p *tenant.Provider) { p.Move(s.http.URL + to) })
		if code, body, _ := b.visitor().get("/connexion/externe/site?next=/compte"); code != 200 || !strings.Contains(body, "eve@example.net") {
			t.Errorf("moved to %s: %d", to, code)
		}
		if _, _, at := eve.get("/compte"); at != "/compte" {
			t.Error("the move closed the session")
		}
	}
	if code, _ := s.ask("another-key", b.visitor().leave()); code != 401 {
		t.Errorf("a site without the key: %d", code)
	}
	put(func(p *tenant.Provider) { p.Move(first) })
	if set, _ := b.st.PortalSettings(ctx); len(set.Providers) == 0 || slices.ContainsFunc(set.Providers, func(p tenant.Provider) bool { return p.Origin != "" }) {
		t.Error("back to the first address, still moved")
	}
	// Other customer numbers: never the same accounts.
	put(func(p *tenant.Provider) { p.Billing = "whmcs:main" })
	if code, _, _ := b.visitor().get("/connexion/externe/site"); code != 403 {
		t.Errorf("another billing opens the account: %d", code)
	}
}
