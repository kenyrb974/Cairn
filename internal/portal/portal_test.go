package portal

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	branding "github.com/kenyrb974/cairn/internal/brand"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/oidc/oidctest"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/status"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/webkit"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

const password = "correct horse battery"

var (
	hashOnce sync.Once
	hash     string
)

func passwordHash(t *testing.T) string {
	hashOnce.Do(func() {
		var err error
		if hash, err = store.HashPassword(password); err != nil {
			t.Fatal(err)
		}
	})
	return hash
}

func ref(system, id string) core.SourceRef {
	return core.SourceRef{System: system, Instance: "main", ID: id}
}

func serviceID(n string) string { return tenant.ID(ref("clientxcms", n).String()) }

func inventory(now time.Time) *core.Inventory {
	backup := func(id, server string, st core.BackupStatus, ago time.Duration) core.Backup {
		target := ref("pterodactyl", server)
		return core.Backup{Ref: ref("s3", id), Name: id, Location: "hidden-bucket", CreatedAt: now.Add(-ago), Size: 3 << 20, Status: st, Target: &target}
	}
	return &core.Inventory{
		CollectedAt: now.Add(-time.Minute),
		Sources:     []core.SourceInfo{{Name: "main", Kind: core.KindBackup}},
		Customers: []core.Customer{
			{Ref: ref("clientxcms", "1"), Email: "alice@example.net", Name: "Alice Martin"},
			{Ref: ref("clientxcms", "2"), Email: "bob@example.net", Name: "Bob Durand"},
			{Ref: ref("clientxcms", "3"), Email: "eve@example.net", Name: "Eve"},
		},
		Services: []core.Service{
			{Ref: ref("clientxcms", "100"), CustomerID: "1", Name: "mc-alice", Product: "Minecraft 4G", Status: core.StatusActive, DueDate: now.AddDate(0, 0, 3)},
			{Ref: ref("clientxcms", "101"), CustomerID: "1", Name: "web-alice", Product: "Web", Status: core.StatusSuspended, DueDate: now.AddDate(0, 0, -9)},
			{Ref: ref("clientxcms", "200"), CustomerID: "2", Name: "mc-bob", Product: "Minecraft 8G", Status: core.StatusActive, DueDate: now.AddDate(0, 0, 20)},
		},
		Servers: []core.Server{
			{Ref: ref("pterodactyl", "10"), UUID: "aaaaaaaa-259b-452e-8b4e-cecc464142ca", Name: "srv-alice", NodeID: "node-1", Endpoints: []netip.AddrPort{netip.MustParseAddrPort("8.8.4.4:25565")}},
			{Ref: ref("pterodactyl", "20"), UUID: "bbbbbbbb-259b-452e-8b4e-cecc464142ca", Name: "srv-bob", NodeID: "node-1", Endpoints: []netip.AddrPort{netip.MustParseAddrPort("8.8.4.4:25566")}},
		},
		Links: []core.Link{
			{Service: ref("clientxcms", "100"), Server: ref("pterodactyl", "10"), Method: "external_id"},
			{Service: ref("clientxcms", "200"), Server: ref("pterodactyl", "20"), Method: "external_id"},
		},
		Backups: []core.Backup{
			backup("save-alice-old", "10", core.BackupOK, 26*time.Hour), backup("save-alice-new", "10", core.BackupFailed, time.Hour),
			backup("save-bob", "20", core.BackupOK, time.Hour),
		},
	}
}

type bench struct {
	*testing.T
	srv   *Server
	st    *memory.Store
	http  *httptest.Server
	sso   *oidctest.Provider
	start time.Time
	clock struct {
		sync.Mutex
		now time.Time
	}
}

func (b *bench) now() time.Time {
	b.clock.Lock()
	defer b.clock.Unlock()
	return b.clock.now
}

func (b *bench) later(d time.Duration) {
	b.clock.Lock()
	defer b.clock.Unlock()
	b.clock.now = b.clock.now.Add(d)
}

func newBench(t *testing.T) *bench {
	t.Parallel()
	b := &bench{T: t, st: memory.New(), sso: oidctest.New()}
	t.Cleanup(b.sso.Close)
	b.clock.now = time.Now().UTC().Truncate(time.Second)
	b.start = b.clock.now
	ctx := context.Background()
	b.must(b.st.SaveInventory(ctx, inventory(b.now())))
	for n, name := range map[string]string{"1": "alice", "2": "bob"} {
		b.must(b.st.CreateClient(ctx, tenant.Account{ID: name, Email: name + "@example.net", Name: name, PasswordHash: passwordHash(t), CreatedAt: b.now()}))
		b.must(b.st.CreateClientAccess(ctx, tenant.Access{ID: "access-" + name, Account: name, Customer: ref("clientxcms", n).String(), Rights: tenant.OwnerRights(), CreatedAt: b.now()}))
	}
	box := &secret.Box{Env: strings.Repeat("k", 40)}
	b.srv = &Server{Store: b.st, Now: b.now, Version: "test", Box: box, Logf: t.Logf}
	h, err := b.srv.Handler()
	b.must(err)
	b.srv.visits, b.srv.logins = webkit.NewLimiter(1000, 100000), webkit.NewLimiter(1000, 100000)
	b.http = httptest.NewServer(h)
	t.Cleanup(b.http.Close)
	p := tenant.Provider{ID: "sso", Label: "Mon SSO", Issuer: b.sso.URL, ClientID: oidctest.ClientID}
	p.SealedSecret, err = box.Seal(oidctest.ClientSecret, p.SecretContext())
	b.must(err)
	b.must(b.st.SavePortalSettings(ctx, tenant.Settings{Open: true, Title: "Chez Hébergeur", PublicURL: b.http.URL, Providers: []tenant.Provider{p}}))
	return b
}

func (b *bench) must(err error) {
	b.Helper()
	if err != nil {
		b.Fatal(err)
	}
}

// visitor is a browser. It follows redirects, the provider's included.
type visitor struct {
	b *bench
	c *http.Client
}

func (b *bench) visitor() *visitor {
	jar, _ := cookiejar.New(nil)
	return &visitor{b, &http.Client{Jar: jar}}
}

func (v *visitor) do(method, path string, form url.Values, change func(*http.Request)) (int, string, string) {
	v.b.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	if !strings.HasPrefix(path, "http") {
		path = v.b.http.URL + path
	}
	req, err := http.NewRequest(method, path, body)
	v.b.must(err)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", v.b.http.URL)
	}
	if change != nil {
		change(req)
	}
	res, err := v.c.Do(req)
	v.b.must(err)
	defer res.Body.Close()
	out, err := io.ReadAll(res.Body)
	v.b.must(err)
	return res.StatusCode, string(out), res.Request.URL.Path
}

func (v *visitor) get(path string) (int, string, string) { return v.do("GET", path, nil, nil) }

var csrfField = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

func (v *visitor) csrf() string {
	v.b.Helper()
	_, body, _ := v.get("/compte")
	f := csrfField.FindStringSubmatch(body)
	if f == nil {
		v.b.Fatalf("no form in %s", body)
	}
	return f[1]
}

func (v *visitor) post(path string, form url.Values) (int, string, string) {
	v.b.Helper()
	form = cloned(form)
	form.Set("csrf", v.csrf())
	return v.do("POST", path, form, nil)
}

func cloned(f url.Values) url.Values {
	out := url.Values{}
	for k, v := range f {
		out[k] = v
	}
	return out
}

func (v *visitor) login(email, pw string) (int, string, string) {
	return v.do("POST", "/connexion", url.Values{"email": {email}, "password": {pw}}, nil)
}

func (b *bench) as(name string) *visitor {
	b.Helper()
	v := b.visitor()
	if code, body, _ := v.login(name+"@example.net", password); code != 200 || !strings.Contains(body, "Déconnexion") {
		b.Fatalf("sign-in of %s: %d %s", name, code, body)
	}
	return v
}

func contains(t testing.TB, what, body string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("%s: %q missing", what, w)
		}
	}
}

func lacks(t testing.TB, what, body string, not ...string) {
	t.Helper()
	for _, w := range not {
		if strings.Contains(body, w) {
			t.Errorf("%s: holds %q", what, w)
		}
	}
}

var pages = []string{"/", "/services", "/statistiques", "/sauvegardes", "/protections", "/collaborateurs", "/notifications", "/compte"}

// The portal must stay unable to act on the hoster's systems.
func TestPortalImports(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil {
		t.Skip("go list:", err)
	}
	for _, dep := range strings.Fields(string(out)) {
		if strings.HasPrefix(dep, "github.com/kenyrb974/cairn/adapters") || strings.HasSuffix(dep, "/cairn/internal/web") ||
			strings.HasSuffix(dep, "/cairn/internal/action") || strings.HasSuffix(dep, "/cairn/internal/config") {
			t.Errorf("the portal imports %s", dep)
		}
	}
}

func TestPages(t *testing.T) {
	b := newBench(t)
	alice := b.as("alice")
	want := map[string][]string{
		"/":               {"mc-alice", "web-alice", "8.8.4.4<", "À regarder", "mc-alice : la dernière sauvegarde a échoué"},
		"/services":       {"mc-alice", "web-alice", "Suspendu", "8.8.4.4<"},
		"/statistiques":   {"mc-alice", "3,0 Mio", "ne sont pas mesurés"},
		"/sauvegardes":    {"save-alice-old", "save-alice-new", "Échouée"},
		"/protections":    {"mc-alice", "ne sont pas mesurées"},
		"/collaborateurs": {"alice@example.net", "Inviter"},
		"/notifications":  {"web-alice est suspendu", "mc-alice : prochaine échéance", "mc-alice : la dernière sauvegarde a échoué"},
		"/compte":         {"Mon SSO", "Jetons"},
	}
	for _, p := range pages {
		code, body, _ := alice.get(p)
		if code != 200 {
			t.Errorf("%s: %d", p, code)
		}
		contains(t, p, body, want[p]...)
		lacks(t, p, body, "bob", "Bob", "node-1", "hidden-bucket", "pterodactyl", "clientxcms", "%!")
	}
	code, body, _ := alice.get("/services/" + serviceID("100"))
	if code != 200 {
		t.Error(code)
	}
	contains(t, "service", body, "mc-alice", "srv-alice", "Minecraft 4G")
}

// Two customers: nothing of the one is reachable by the other, by any
// address or any form.
func TestCrossAccess(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	b.must(b.st.CreateClient(ctx, tenant.Account{ID: "carol", Email: "carol@example.net", Name: "carol", PasswordHash: passwordHash(t)}))
	b.must(b.st.CreateClientAccess(ctx, tenant.Access{ID: "access-carol", Account: "carol", Customer: ref("clientxcms", "1").String(), Parent: "access-alice",
		Rights: tenant.Rights{Sections: []string{tenant.SecServices}, AllServices: true}, CreatedAt: b.now()}))
	_, inv, err := tenant.NewInvite("dan@example.net", ref("clientxcms", "1").String(), tenant.Rights{Sections: []string{tenant.SecServices}, AllServices: true}, "access-alice", "t", b.now())
	b.must(err)
	b.must(b.st.CreateClientInvite(ctx, inv))
	raw, tok, err := tenant.NewToken(tenant.Access{ID: "access-alice", Account: "alice", Rights: tenant.OwnerRights()}, "t", []string{tenant.SecServices}, 5, b.now())
	b.must(err)
	b.must(b.st.CreateClientToken(ctx, tok))

	bob := b.as("bob")
	for _, p := range pages {
		_, body, _ := bob.get(p)
		lacks(t, "bob "+p, body, "alice", "Alice", "carol")
	}
	foreign, foreignBody, _ := bob.get("/services/" + serviceID("100"))
	missing, missingBody, _ := bob.get("/services/0000000000000000")
	scrub := func(s string) string {
		return regexp.MustCompile(`next=[^"]*`).ReplaceAllString(csrfField.ReplaceAllString(s, ""), "")
	}
	if foreign != 404 || missing != 404 || scrub(foreignBody) != scrub(missingBody) {
		t.Errorf("a foreign service answers %d, an unknown one %d", foreign, missing)
	}
	for _, p := range []string{"/collaborateurs/access-carol/retirer", "/collaborateurs/access-alice/retirer", "/collaborateurs/invitations/" + inv.ID + "/annuler", "/compte/jetons/" + tok.ID + "/revoquer"} {
		if code, _, _ := bob.post(p, nil); code != 404 {
			t.Errorf("%s by Bob: %d", p, code)
		}
	}
	if code, _, _ := bob.post("/collaborateurs", url.Values{"email": {"x@example.net"}, "scope": {"some"}, "section": {"services"}, "service": {serviceID("100")}}); code != 422 {
		t.Errorf("Bob shares the service of Alice: %d", code)
	}
	bob.post("/espace", url.Values{"access": {"access-alice"}})
	if _, body, _ := bob.get("/services"); strings.Contains(body, "alice") {
		t.Error("Bob switched to the customer of Alice")
	}
	// Nothing changed for Alice.
	if code, _ := b.api(raw, "/services"); code != 200 {
		t.Errorf("token of Alice: %d", code)
	}
	if members, pending, err := tenant.Members(ctx, b.st, ref("clientxcms", "1").String(), b.now()); err != nil || len(members) != 2 || len(pending) != 1 {
		t.Errorf("members %d, invites %d, %v", len(members), len(pending), err)
	}
}

func TestCollaborator(t *testing.T) {
	b := newBench(t)
	alice := b.as("alice")
	code, body, _ := alice.post("/collaborateurs", url.Values{"email": {"carol@example.net"}, "scope": {"some"}, "section": {"services"}, "service": {serviceID("101")}, "days": {"0"}})
	link := regexp.MustCompile(`/invitation/[A-Za-z0-9_-]+`).FindString(body)
	if code != 200 || link == "" {
		t.Fatalf("invite: %d %s", code, body)
	}
	if _, body, _ := alice.get("/collaborateurs"); strings.Contains(body, link) {
		t.Error("the link is shown twice")
	}
	carol := b.visitor()
	_, body, _ = carol.get(link)
	contains(t, "invite", body, "carol@example.net", "Créer mon compte")
	if code, _, _ := carol.do("POST", link, url.Values{"name": {"Carol"}, "new": {"short"}, "again": {"short"}}, nil); code != 422 {
		t.Errorf("short password: %d", code)
	}
	code, body, at := carol.do("POST", link, url.Values{"name": {"Carol"}, "new": {password}, "again": {password}}, nil)
	if code != 200 || at != "/" {
		t.Fatalf("join: %d at %s: %s", code, at, body)
	}
	contains(t, "services of Carol", body, "web-alice", "Collaborateur")
	lacks(t, "services of Carol", body, "mc-alice")
	if code, _, _ := b.visitor().get(link); code != 404 {
		t.Errorf("used link: %d", code)
	}
	for _, p := range []string{"/collaborateurs", "/sauvegardes", "/statistiques", "/protections"} {
		if code, _, _ := carol.get(p); code != 403 {
			t.Errorf("Carol at %s: %d", p, code)
		}
	}
	if code, _, _ := carol.get("/services/" + serviceID("100")); code != 404 {
		t.Errorf("service not shared: %d", code)
	}
	if _, body, _ := carol.get("/notifications"); strings.Contains(body, "sauvegarde a échoué") || strings.Contains(body, "mc-alice") {
		t.Error("notifications wider than the access")
	}
	for path, form := range map[string]url.Values{
		"/collaborateurs":                      {"email": {"z@example.net"}, "scope": {"all"}, "section": {"services"}},
		"/collaborateurs/access-alice/retirer": {},
	} {
		if code, _, _ := carol.post(path, form); code != 403 {
			t.Errorf("Carol posts %s: %d", path, code)
		}
	}
	if code, _, _ := carol.post("/compte/jetons", url.Values{"name": {"t"}, "days": {"5"}, "section": {"backups"}}); code != 422 {
		t.Errorf("token wider than the access: %d", code)
	}
	// Removed: the very next request sees nothing.
	_, body, _ = alice.get("/collaborateurs")
	remove := regexp.MustCompile(`/collaborateurs/[^/"]+/retirer`).FindString(body)
	if code, _, _ := alice.post(remove, nil); code != 200 {
		t.Fatalf("remove: %d", code)
	}
	if code, body, _ := carol.get("/services"); code != 403 || strings.Contains(body, "web-alice") {
		t.Errorf("after removal: %d", code)
	}
}

func TestSignIn(t *testing.T) {
	b := newBench(t)
	v := b.visitor()
	for _, p := range append([]string{"/", "/services/" + serviceID("100")}, pages...) {
		if _, body, at := v.get(p); at != "/connexion" || strings.Contains(body, "alice") {
			t.Errorf("%s without an account leads to %s", p, at)
		}
	}
	codeKnown, bodyKnown, _ := v.login("alice@example.net", "wrong password!")
	codeUnknown, bodyUnknown, _ := v.login("nobody@example.net", "wrong password!")
	if codeKnown != 401 || codeUnknown != 401 || strings.ReplaceAll(bodyKnown, "alice@", "nobody@") != bodyUnknown {
		t.Error("the answer tells whether an address has an account")
	}
	// Open redirects.
	for _, next := range []string{"https://evil.example/", "//evil.example", `/\evil.example`} {
		_, _, at := b.visitor().do("POST", "/connexion", url.Values{"email": {"alice@example.net"}, "password": {password}, "next": {next}}, nil)
		if at != "/" {
			t.Errorf("next %q leads to %s", next, at)
		}
	}
	alice := b.as("alice")
	other := b.as("alice")
	if code, _, _ := alice.post("/compte/mot-de-passe", url.Values{"current": {"nope"}, "new": {"another good one"}, "again": {"another good one"}}); code != 422 {
		t.Errorf("wrong current password: %d", code)
	}
	if code, body, _ := alice.post("/compte/mot-de-passe", url.Values{"current": {password}, "new": {"another good one"}, "again": {"another good one"}}); code != 200 || !strings.Contains(body, "Mot de passe enregistré") {
		t.Errorf("password: %d", code)
	}
	if _, _, at := other.get("/services"); at != "/connexion" {
		t.Error("the other session outlived the password")
	}
	if _, _, at := alice.get("/services"); at != "/services" {
		t.Error("the session that changed the password was closed")
	}
	b.later(sessionIdle + time.Minute)
	if _, _, at := alice.get("/services"); at != "/connexion" {
		t.Error("idle session still open")
	}
	bob := b.as("bob")
	bob.post("/deconnexion", nil)
	if _, _, at := bob.get("/services"); at != "/connexion" {
		t.Error("signed out, still in")
	}
}

func TestForms(t *testing.T) {
	b := newBench(t)
	alice := b.as("alice")
	csrf := alice.csrf()
	forms := []string{"/notifications", "/collaborateurs", "/collaborateurs/x/retirer", "/collaborateurs/invitations/x/annuler", "/compte/mot-de-passe",
		"/compte/externe/sso/retirer", "/compte/jetons", "/compte/jetons/x/revoquer", "/espace", "/deconnexion"}
	for _, p := range forms {
		if code, _, _ := alice.do("POST", p, url.Values{}, nil); code != 403 {
			t.Errorf("%s without a token: %d", p, code)
		}
		if code, _, _ := alice.do("POST", p, url.Values{"csrf": {csrf}}, func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }); code != 403 {
			t.Errorf("%s from another site: %d", p, code)
		}
	}
	if code, _, _ := b.visitor().do("POST", "/connexion", url.Values{"email": {"alice@example.net"}, "password": {password}},
		func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }); code != 403 {
		t.Errorf("sign-in from another site: %d", code)
	}
	if _, _, at := alice.get("/services"); at != "/services" {
		t.Error("a refused form signed Alice out")
	}
}

func TestLimits(t *testing.T) {
	b := newBench(t)
	b.srv.logins = webkit.NewLimiter(5.0/60, 5)
	v := b.visitor()
	last := 0
	for range 6 {
		last, _, _ = v.login("alice@example.net", "wrong password!")
	}
	if last != 429 {
		t.Errorf("6th attempt: %d", last)
	}
	b.srv.visits = webkit.NewLimiter(1, 3)
	for range 4 {
		last, _, _ = v.get("/connexion")
	}
	if last != 429 {
		t.Errorf("4th page: %d", last)
	}
}

func TestInjection(t *testing.T) {
	b := newBench(t)
	const bad = `<script>alert(1)</script>`
	inv := inventory(b.now())
	inv.Services[0].Name, inv.Customers[0].Name, inv.Backups[0].Name = bad, bad, bad
	b.must(b.st.SaveInventory(context.Background(), inv))
	b.later(indexTTL + time.Second)
	alice := b.as("alice")
	for _, p := range pages {
		_, body, _ := alice.get(p)
		lacks(t, p, body, "<script")
	}
	_, body, _ := b.visitor().get("/connexion?next=" + url.QueryEscape(`/"><script>`))
	lacks(t, "sign-in", body, "<script")
}

func TestClosedPortal(t *testing.T) {
	b := newBench(t)
	alice := b.as("alice")
	raw, _ := b.token(alice, "services")
	set, _ := b.st.PortalSettings(context.Background())
	set.Open = false
	b.must(b.st.SavePortalSettings(context.Background(), set))
	for _, p := range append([]string{"/connexion", "/invitation/x", "/connexion/externe/sso"}, pages...) {
		if code, _, _ := alice.get(p); code != 503 {
			t.Errorf("%s: %d", p, code)
		}
	}
	if code, _ := b.api(raw, "/services"); code != 401 {
		t.Errorf("API: %d", code)
	}
	for _, p := range []string{"/healthz", "/readyz", "/static/cairn.css"} {
		if code, _, _ := alice.get(p); code != 200 {
			t.Errorf("%s: %d", p, code)
		}
	}
}

func TestNotifications(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	b.must(b.st.InsertNotice(ctx, status.Notice{ID: "n1", Kind: status.KindIncident, Title: "Panne réseau", Body: "On regarde.", Public: true, StartsAt: b.now(), CreatedAt: b.now()}))
	b.must(b.st.InsertNotice(ctx, status.Notice{ID: "n2", Kind: status.KindIncident, Title: "Note interne", StartsAt: b.now(), CreatedAt: b.now()}))
	alice := b.as("alice")
	_, body, _ := alice.get("/notifications")
	lacks(t, "status page not published", body, "Panne réseau", "Note interne")
	p, err := b.st.StatusPage(ctx)
	b.must(err)
	p.Public = true
	b.must(b.st.SaveStatusPage(ctx, p))
	_, body, _ = alice.get("/notifications")
	contains(t, "published", body, "Panne réseau", "(non lue)")
	lacks(t, "published", body, "Note interne")
	_, body, _ = alice.post("/notifications", nil)
	lacks(t, "read", body, "(non lue)")
	contains(t, "read", body, "Panne réseau")
	_, body, _ = b.as("bob").get("/notifications")
	contains(t, "Bob has not read it", body, "(non lue)")
}

func TestSeveralCustomers(t *testing.T) {
	b := newBench(t)
	b.must(b.st.CreateClientAccess(context.Background(), tenant.Access{ID: "both", Account: "alice", Customer: ref("clientxcms", "2").String(), Parent: "access-bob",
		Rights: tenant.Rights{Sections: []string{tenant.SecServices}, AllServices: true}, CreatedAt: b.now().Add(time.Second)}))
	alice := b.as("alice")
	_, body, _ := alice.get("/services")
	contains(t, "own", body, "mc-alice", "Bob Durand")
	lacks(t, "own", body, "mc-bob")
	_, body, _ = alice.post("/espace", url.Values{"access": {"both"}})
	contains(t, "Bob's", body, "mc-bob")
	lacks(t, "Bob's", body, "mc-alice")
	if code, _, _ := alice.get("/collaborateurs"); code != 403 {
		t.Errorf("collaborators of Bob: %d", code)
	}
}

// The customer left the inventory: nothing is shown, and it is said.
func TestCustomerGone(t *testing.T) {
	b := newBench(t)
	alice := b.as("alice")
	inv := inventory(b.now())
	inv.Customers = inv.Customers[1:]
	b.must(b.st.SaveInventory(context.Background(), inv))
	b.later(indexTTL + time.Second)
	code, body, _ := alice.get("/services")
	if code != 200 {
		t.Error(code)
	}
	contains(t, "gone", body, "ne sont pas lisibles")
	lacks(t, "gone", body, "mc-alice")
}

// --- external sign-in ----------------------------------------------------------

func TestExternalSignIn(t *testing.T) {
	b := newBench(t)
	b.sso.SignIn(oidctest.Person{Subject: "sub-alice", Email: "alice@example.net", Name: "Alice", Verified: true})
	// The address of an existing account gives nothing by itself.
	if code, body, _ := b.visitor().get("/connexion/externe/sso"); code != 403 || !strings.Contains(body, "Compte inconnu") {
		t.Fatalf("unlinked: %d %s", code, body)
	}
	alice := b.as("alice")
	if _, body, _ := alice.get("/compte/externe/sso"); strings.Contains(body, "liée à votre compte") {
		t.Error("linked without the key of the page")
	}
	_, body, _ := alice.get("/compte")
	link := strings.ReplaceAll(regexp.MustCompile(`/compte/externe/sso\?cle=[0-9a-f]+`).FindString(body), "&amp;", "&")
	if _, body, _ = alice.get(link); !strings.Contains(body, "Connexion externe liée") {
		t.Fatalf("link: %s", body)
	}
	back := b.visitor()
	if code, body, at := back.get("/connexion/externe/sso?next=/sauvegardes"); code != 200 || at != "/sauvegardes" || !strings.Contains(body, "save-alice-new") {
		t.Fatalf("linked sign-in: %d at %s", code, at)
	}
	// Bob cannot link the same identity.
	bob := b.as("bob")
	_, body, _ = bob.get("/compte")
	link = regexp.MustCompile(`/compte/externe/sso\?cle=[0-9a-f]+`).FindString(body)
	if _, body, _ = bob.get(link); !strings.Contains(body, "déjà liée à un compte") {
		t.Error("one identity, two accounts")
	}
	if code, body, _ := alice.post("/compte/externe/sso/retirer", nil); code != 200 || !strings.Contains(body, "retirée") {
		t.Errorf("unlink: %d", code)
	}
	if code, _, _ := b.visitor().get("/connexion/externe/sso"); code != 403 {
		t.Errorf("after unlinking: %d", code)
	}
}

// A session lasts no longer than the external sign-in that opened it.
func TestExternalSessionsEnd(t *testing.T) {
	ctx := context.Background()
	open := func(v *visitor) bool {
		_, _, at := v.get("/compte")
		return at == "/compte"
	}
	linked := func(t *testing.T) (*bench, *visitor) {
		b := newBench(t)
		b.sso.SignIn(oidctest.Person{Subject: "s", Email: "alice@example.net", Verified: true})
		set, err := b.st.PortalSettings(ctx)
		b.must(err)
		b.must(b.st.AddClientIdentity(ctx, "alice", tenant.Identity{Provider: set.Providers[0].Key(), Subject: "s"}))
		v := b.visitor()
		v.get("/connexion/externe/sso")
		if !open(v) {
			t.Fatal("not signed in")
		}
		return b, v
	}
	t.Run("unlinked elsewhere", func(t *testing.T) {
		b, v := linked(t)
		alice := b.as("alice")
		alice.post("/compte/externe/sso/retirer", nil)
		if open(v) {
			t.Error("the session outlives the sign-in")
		}
		if !open(alice) {
			t.Error("the password session ended too")
		}
	})
	t.Run("unlinked from itself", func(t *testing.T) {
		_, v := linked(t)
		if code, body, _ := v.post("/compte/externe/sso/retirer", nil); code != 200 || !strings.Contains(body, "retirée") || !open(v) {
			t.Errorf("the one asking is sent away: %d", code)
		}
	})
	t.Run("provider removed", func(t *testing.T) {
		b, v := linked(t)
		alice := b.as("alice")
		set, _ := b.st.PortalSettings(ctx)
		set.Providers = nil
		b.must(b.st.SavePortalSettings(ctx, set))
		if open(v) {
			t.Error("the session outlives the provider")
		}
		if !open(alice) {
			t.Error("the password session ended too")
		}
	})
}

// The return only works for the browser that left, and once.
func TestExternalReturn(t *testing.T) {
	b := newBench(t)
	b.sso.SignIn(oidctest.Person{Subject: "s", Email: "alice@example.net", Verified: true})
	set, err := b.st.PortalSettings(context.Background())
	b.must(err)
	b.must(b.st.AddClientIdentity(context.Background(), "alice", tenant.Identity{Provider: set.Providers[0].Key(), Subject: "s"}))
	attacker := b.visitor()
	attacker.c.CheckRedirect = func(r *http.Request, _ []*http.Request) error {
		if strings.Contains(r.URL.Path, "/retour") {
			return http.ErrUseLastResponse
		}
		return nil
	}
	req, _ := http.NewRequest("GET", b.http.URL+"/connexion/externe/sso", nil)
	res, err := attacker.c.Do(req)
	b.must(err)
	res.Body.Close()
	back := res.Header.Get("Location")
	if !strings.Contains(back, "/retour?") {
		t.Fatalf("no return: %q", back)
	}
	if code, _, _ := b.visitor().get(back); code != 400 {
		t.Errorf("return in another browser: %d", code)
	}
	if code, _, _ := attacker.get(back); code != 303 && code != 200 {
		t.Errorf("own return: %d", code)
	}
	if code, _, _ := attacker.get(back); code != 400 {
		t.Errorf("second return: %d", code)
	}
	// Another provider under the same name knows someone else as "s".
	other := set
	other.Providers = []tenant.Provider{set.Providers[0]}
	other.Providers[0].Issuer = "https://other.example"
	if _, err := b.st.ClientByIdentity(context.Background(), other.Providers[0].Key(), "s"); err == nil {
		t.Error("a replaced provider signs in the accounts of the former one")
	}
	for _, p := range []string{"/connexion/externe/sso/retour", "/connexion/externe/sso/retour?state=x&code=y", "/connexion/externe/other/retour?state=x"} {
		if code, _, _ := b.visitor().get(p); code != 400 {
			t.Errorf("%s: %d", p, code)
		}
	}
	if code, _, _ := b.visitor().get("/connexion/externe/other"); code != 404 {
		t.Errorf("unknown provider: %d", code)
	}
}

func TestExternalMatchesEmail(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	eve := oidctest.Person{Subject: "sub-eve", Email: "eve@example.net", Name: "Eve", Verified: true}
	b.sso.SignIn(eve)
	if code, _, _ := b.visitor().get("/connexion/externe/sso"); code != 403 {
		t.Fatalf("not allowed by the settings: %d", code)
	}
	set, _ := b.st.PortalSettings(ctx)
	set.Providers[0].MatchEmail = true
	b.must(b.st.SavePortalSettings(ctx, set))
	unverified := eve
	unverified.Verified = false
	for name, who := range map[string]oidctest.Person{
		"unverified address": unverified,
		"no such customer":   {Subject: "z", Email: "z@example.net", Verified: true},
		"existing account":   {Subject: "y", Email: "alice@example.net", Verified: true},
	} {
		b.sso.SignIn(who)
		if code, _, _ := b.visitor().get("/connexion/externe/sso"); code != 403 {
			t.Errorf("%s: %d", name, code)
		}
	}
	b.sso.SignIn(eve)
	for range 2 { // creates, then finds
		if code, body, _ := b.visitor().get("/connexion/externe/sso"); code != 200 || !strings.Contains(body, "Titulaire") {
			t.Fatalf("Eve: %d %s", code, body)
		}
	}
	// It is Eve's only way in: it cannot be removed.
	v := b.visitor()
	v.get("/connexion/externe/sso")
	if code, _, _ := v.post("/compte/externe/sso/retirer", nil); code != 409 {
		t.Errorf("last way to sign in removed: %d", code)
	}
}

func TestExternalInvitation(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	secret, i, err := tenant.NewInvite("eve@example.net", ref("clientxcms", "3").String(), tenant.OwnerRights(), "", "t", b.now())
	b.must(err)
	b.must(tenant.Send(ctx, b.st, i, b.now()))
	b.sso.SignIn(oidctest.Person{Subject: "other-address", Email: "eve@work.example", Name: "Eve"})
	if code, body, _ := b.visitor().get("/connexion/externe/sso?invitation=" + secret); code != 200 || !strings.Contains(body, "Titulaire") {
		t.Fatalf("join: %d %s", code, body)
	}
	if code, _, _ := b.visitor().get("/connexion/externe/sso?invitation=" + secret); code != 404 {
		t.Error("invite used twice")
	}
}

// --- API -----------------------------------------------------------------------

func (b *bench) token(v *visitor, sections ...string) (string, string) {
	b.Helper()
	code, body, _ := v.post("/compte/jetons", url.Values{"name": {"bot"}, "days": {"30"}, "section": sections})
	raw := regexp.MustCompile(`cairnc_[A-Za-z0-9_-]{20,}`).FindString(body)
	if code != 200 || raw == "" {
		b.Fatalf("token: %d %s", code, body)
	}
	return raw, body
}

func (b *bench) api(token, path string) (int, string) {
	b.Helper()
	code, body, _ := b.visitor().do("GET", "/api/v1"+path, nil, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) })
	return code, body
}

func TestAPI(t *testing.T) {
	b := newBench(t)
	alice, bob := b.as("alice"), b.as("bob")
	all := []string{"services", "statistics", "backups", "protections"}
	full, _ := b.token(alice, all...)
	bobs, _ := b.token(bob, all...)
	for path, want := range map[string]string{
		"/services": `"name":"mc-alice"`, "/services/" + serviceID("100"): `"addresses":["8.8.4.4:25565"]`, "/statistics": `"unavailable":["cpu"`,
		"/backups": "save-alice-old", "/protections": `"unavailable":["attacks"]`, "/notifications": "web-alice est suspendu",
	} {
		code, body := b.api(full, path)
		if code != 200 || !json.Valid([]byte(body)) {
			t.Errorf("%s: %d %s", path, code, body)
		}
		contains(t, path, body, want)
		lacks(t, path, body, "bob", "node-1", "hidden-bucket", "pterodactyl", "clientxcms")
		if _, body := b.api(bobs, path); strings.Contains(body, "alice") {
			t.Errorf("%s with the token of Bob: %s", path, body)
		}
	}
	if code, _ := b.api(bobs, "/services/"+serviceID("100")); code != 404 {
		t.Errorf("foreign service: %d", code)
	}
	narrow, _ := b.token(alice, "backups")
	if code, _ := b.api(narrow, "/services"); code != 403 {
		t.Errorf("section not granted: %d", code)
	}
	_, body := b.api(narrow, "/notifications")
	contains(t, "narrow", body, "sauvegarde a échoué")
	lacks(t, "narrow", body, "suspendu")
	for _, bad := range []string{"", "x", full + "x", "cairn_abc"} {
		if code, _ := b.api(bad, "/services"); code != 401 {
			t.Errorf("token %q: %d", bad, code)
		}
	}
	// The session cookie opens nothing here, and nothing can be written.
	if code, _, _ := alice.get("/api/v1/services"); code != 401 {
		t.Errorf("cookie on the API: %d", code)
	}
	if code, _, _ := alice.do("POST", "/api/v1/services", url.Values{}, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+full) }); code != 405 {
		t.Errorf("POST: %d", code)
	}

	_, page, _ := alice.get("/compte")
	revoke := regexp.MustCompile(`/compte/jetons/[^/"]+/revoquer`).FindAllString(page, -1)
	for _, p := range revoke {
		alice.post(p, nil)
	}
	if code, _ := b.api(full, "/services"); code != 401 {
		t.Errorf("revoked token: %d", code)
	}
	b.must(b.st.RevokeClientAccess(context.Background(), "access-bob", b.now()))
	if code, _ := b.api(bobs, "/services"); code != 401 {
		t.Errorf("token of a removed access: %d", code)
	}
}

func TestAPILimit(t *testing.T) {
	b := newBench(t)
	raw, _ := b.token(b.as("alice"), "services")
	last := 0
	for range 31 {
		last, _ = b.api(raw, "/services")
	}
	if last != 429 {
		t.Errorf("31st call at once: %d", last)
	}
}

// --- headers and languages --------------------------------------------------------

func TestHeaders(t *testing.T) {
	b := newBench(t)
	res, err := http.Get(b.http.URL + "/connexion")
	b.must(err)
	res.Body.Close()
	for h, want := range map[string]string{"Content-Security-Policy": "default-src 'none'", "X-Frame-Options": "DENY", "X-Content-Type-Options": "nosniff", "Cache-Control": "no-store"} {
		if !strings.Contains(res.Header.Get(h), want) {
			t.Errorf("%s: %q", h, res.Header.Get(h))
		}
	}
	jar := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequest("POST", b.http.URL+"/connexion", strings.NewReader(url.Values{"email": {"alice@example.net"}, "password": {password}}.Encode()))
	b.must(err)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", b.http.URL)
	res, err = jar.Do(req)
	b.must(err)
	res.Body.Close()
	if c := res.Header.Get("Set-Cookie"); !strings.Contains(c, "HttpOnly") || !strings.Contains(c, "SameSite=Lax") {
		t.Errorf("cookie: %q", c)
	}
}

// The portal wears the look of the hoster, before any sign-in, and keeps the
// title chosen for customers.
func TestBrand(t *testing.T) {
	b := newBench(t)
	const logo = `<svg xmlns="http://www.w3.org/2000/svg"/>`
	b.must(b.st.SaveBrand(context.Background(), branding.Brand{Name: "Démo Cloud", Color: "#e4572e", Logo: &branding.Image{Type: branding.SVG, Data: []byte(logo)}}))
	v := b.visitor()
	_, body, _ := v.get("/connexion")
	contains(t, "/connexion", body, "Chez Hébergeur", branding.Prefix+"logo?v=", branding.Prefix+"couleurs.css?v=")
	if code, body, _ := v.get(branding.Prefix + "logo"); code != 200 || body != logo {
		t.Errorf("logo: %d %s", code, body)
	}
	set, err := b.st.PortalSettings(context.Background())
	b.must(err)
	set.Title = ""
	b.must(b.st.SavePortalSettings(context.Background(), set))
	_, body, _ = v.get("/connexion")
	contains(t, "without a title", body, "Démo Cloud")
}

// A page of an extension is shown to the owner of its customer, and to
// nobody else: not another customer, not a collaborator, not a visitor.
func TestExtensionPages(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	page := func(customer, text string) tenant.Page {
		view := protocol.View{Title: "Vos <b>stats</b>", Blocks: []protocol.Block{
			{Type: "text", Text: text}, {Type: "text", Text: "<script>alert(1)</script>"}, {Type: "notice", Tone: "error", Text: "attention"},
			{Type: "stats", Stats: []protocol.Stat{{Label: "Visites", Value: "42", Tone: "ok"}}}, {Type: "table", Columns: []string{"Col"}, Rows: [][]string{{"cell"}}},
			{Type: "list", Items: []string{"item"}}}}
		return tenant.Page{Extension: "org.exemple.stats", Customer: ref("clientxcms", customer).String(), Label: "Mes visites",
			Views: map[string]protocol.View{"fr": view, "en": view}, At: b.now()}
	}
	b.must(b.st.SavePortalPage(ctx, page("1", "pour-alice")))
	alice, bob := b.as("alice"), b.as("bob")
	const url = "/pages/org.exemple.stats"

	code, body, _ := alice.get(url)
	contains(t, "alice", body, "pour-alice", "Mes visites", "&lt;script&gt;", "banner-bad", "42", "cell", "item", `aria-current="page"`)
	lacks(t, "alice", body, "<script>", "<b>stats")
	if code != 200 {
		t.Errorf("alice: %d", code)
	}
	// Bob has no page of this extension: same answer as one that does not exist.
	code, body, _ = bob.get(url)
	lacks(t, "bob", body, "pour-alice", "Mes visites")
	other, _, _ := bob.get("/pages/org.exemple.rien")
	if code != 404 || other != 404 {
		t.Errorf("bob: %d, unknown: %d", code, other)
	}
	// Then he has his own, and each keeps theirs.
	b.must(b.st.SavePortalPage(ctx, page("2", "pour-bob")))
	_, body, _ = bob.get(url)
	contains(t, "bob", body, "pour-bob")
	lacks(t, "bob", body, "pour-alice")
	_, body, _ = alice.get(url)
	lacks(t, "alice", body, "pour-bob")

	// A collaborator of Alice, even with everything ticked, does not see it.
	b.must(b.st.CreateClient(ctx, tenant.Account{ID: "carl", Email: "carl@example.net", Name: "carl", PasswordHash: passwordHash(t), CreatedAt: b.now()}))
	b.must(b.st.CreateClientAccess(ctx, tenant.Access{ID: "access-carl", Account: "carl", Customer: ref("clientxcms", "1").String(), Parent: "access-alice",
		Rights: tenant.Rights{AllServices: true, Sections: tenant.Sections}, CreatedAt: b.now()}))
	carl := b.as("carl")
	code, body, _ = carl.get(url)
	lacks(t, "collaborator", body, "pour-alice", "Mes visites")
	if code != 403 {
		t.Errorf("collaborator: %d", code)
	}
	if _, body, at := b.visitor().get(url); at != "/connexion" || strings.Contains(body, "pour-alice") {
		t.Errorf("visitor: led to %s", at)
	}
	// Alice loses her access: the page goes with it, at the next request.
	b.must(b.st.RevokeClientAccess(ctx, "access-alice", b.now()))
	if code, body, _ := alice.get(url); code != 403 || strings.Contains(body, "pour-alice") {
		t.Errorf("revoked: %d", code)
	}
}

// A form of an extension is left for the console, checked, once, for the
// customer of the current access, and its answer is shown to them only.
func TestExtensionForms(t *testing.T) {
	b := newBench(t)
	b.srv.patience = 10 * time.Second // the answers come: only a loaded machine is slow
	ctx := context.Background()
	const address = "/pages/org.exemple.stats"
	save := func(customer, id string) {
		view := protocol.View{Blocks: []protocol.Block{{Type: "form", Form: &protocol.Form{Name: "order", Button: "Commander", Confirm: "Je confirme", Fields: []protocol.Field{
			{Name: "size", Label: "Taille <i>", Type: "number", Required: true}, {Name: "id", Type: "hidden", Value: id}}}}}}
		b.must(b.st.SavePortalPage(ctx, tenant.Page{Extension: "org.exemple.stats", Customer: ref("clientxcms", customer).String(), Label: "Mes visites",
			Views: map[string]protocol.View{"fr": view, "en": view}, At: b.now()}))
	}
	save("1", "7")
	alice, bob := b.as("alice"), b.as("bob")
	version := regexp.MustCompile(`name="version" value="([^"]+)"`)
	form := func() url.Values {
		_, body, _ := alice.get(address)
		contains(t, "form", body, "Taille &lt;i&gt;", "Commander", "Je confirme")
		lacks(t, "form", body, `value="7"`) // a hidden field stays here
		return url.Values{"formulaire": {"order"}, "version": {version.FindStringSubmatch(body)[1]}, "champ.size": {"3"}, "confirmation": {"oui"}}
	}
	// answer plays the console.
	answer := func(e tenant.Entry) <-chan tenant.Entry {
		got := make(chan tenant.Entry, 1)
		go func() {
			for range 2000 { // ten seconds: a loaded machine is slow to send
				if x, err := b.st.TakeEntry(ctx, false, b.now()); err == nil {
					got <- x
					x.State, x.Message, x.Tone, x.Errors, x.Written = e.State, e.Message, e.Tone, e.Errors, e.Written
					_ = b.st.EndEntry(ctx, x)
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
			close(got)
		}()
		return got
	}

	for name, change := range map[string]func(url.Values){
		"Écrivez un nombre.":                func(f url.Values) { f.Set("champ.size", "x") },
		"Ce champ est obligatoire.":         func(f url.Values) { f.Del("champ.size") },
		"Cochez la case":                    func(f url.Values) { f.Del("confirmation") },
		"Cette page a changé entre-temps.":  func(f url.Values) { f.Set("version", "0") },
		"Cette page a changé entre-temps. ": func(f url.Values) { f.Set("formulaire", "other") },
	} {
		f := form()
		change(f)
		if code, body, _ := alice.post(address, f); code != 422 && code != 409 || !strings.Contains(body, name) {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if _, err := b.st.TakeEntry(ctx, false, b.now()); err == nil {
		t.Fatal("something was sent")
	}

	got := answer(tenant.Entry{State: tenant.EntryDone, Message: "Merci <b>", Written: true})
	_, body, _ := alice.post(address, form())
	contains(t, "answer", body, "Merci &lt;b&gt;", "banner-ok")
	e := <-got
	if e.Customer != ref("clientxcms", "1").String() || e.Values["size"] != "3" || e.Values["id"] != "7" || len(e.Values) != 2 || e.Lang != "fr" {
		t.Errorf("sent: %+v", e)
	}
	save("2", "9")
	_, body, _ = alice.get(address + "?envoi=" + e.ID)
	contains(t, "answer, later", body, "Merci")
	_, body, _ = bob.get(address + "?envoi=" + e.ID)
	lacks(t, "the answer of Alice, to Bob", body, "Merci", "banner-ok")

	// Refused by the extension: what was typed is still there.
	answer(tenant.Entry{State: tenant.EntryDone, Errors: map[string]string{"size": "Trop grand"}, Written: true})
	code, body, _ := alice.post(address, form())
	contains(t, "refused", body, "Trop grand", `value="3"`, "Corrigez les champs")
	if code != 422 {
		t.Errorf("refused: %d", code)
	}
	answer(tenant.Entry{State: tenant.EntryFailed, Message: "Cette page n'est pas disponible pour le moment. Réessayez plus tard."})
	_, body, _ = alice.post(address, form())
	contains(t, "failed", body, "disponible pour le moment", "banner-bad")

	// Nobody answers: they come back, and cannot pile up forms.
	b.srv.patience = 50 * time.Millisecond
	for range tenant.MaxEntriesOpen {
		_, body, _ = alice.post(address, form())
	}
	contains(t, "waiting", body, "en cours de traitement", "Actualiser")
	if code, body, _ := alice.post(address, form()); code != 429 || !strings.Contains(body, "Trop d&#39;envois") {
		t.Errorf("too many: %d", code)
	}
	if code, _, _ := bob.post("/pages/org.exemple.rien", url.Values{}); code != 404 {
		t.Errorf("unknown page: %d", code)
	}
}

// The other pages of an extension: in the menu, linked, with their own forms.
func TestExtensionSubPages(t *testing.T) {
	b := newBench(t)
	b.srv.patience = 50 * time.Millisecond
	ctx := context.Background()
	both := func(v protocol.View) map[string]protocol.View { return map[string]protocol.View{"fr": v, "en": v} }
	tabs := protocol.Block{Type: "tabs", Links: []protocol.Link{{Label: "Résumé <b>", Path: ""}, {Label: "Commander", Path: "orders"}}}
	b.must(b.st.SavePortalPage(ctx, tenant.Page{Extension: "org.exemple.stats", Customer: ref("clientxcms", "1").String(), Label: "Mes visites", At: b.now(),
		Views: both(protocol.View{Blocks: []protocol.Block{tabs, {Type: "text", Text: "accueil"}}}),
		More: []tenant.SubPage{{Path: "orders", Label: "Commandes <i>", Labels: map[string]string{"en": "Orders"}, Views: both(protocol.View{Blocks: []protocol.Block{tabs,
			{Type: "links", Links: []protocol.Link{{Label: "Retour", Path: ""}}},
			{Type: "form", Form: &protocol.Form{Name: "order", Button: "Go", Fields: []protocol.Field{{Name: "size", Label: "Taille", Type: "text"}}}}}})}}}))
	alice, bob := b.as("alice"), b.as("bob")
	const main, sub = "/pages/org.exemple.stats", "/pages/org.exemple.stats/orders"
	_, body, _ := alice.get(main)
	contains(t, "main page", body, "accueil", "Résumé &lt;b&gt;", `href="`+sub+`" class="nav-sub"`, "Commandes &lt;i&gt;", `<a href="`+main+`" aria-current="page">Résumé`)
	code, body, _ := alice.get(sub)
	contains(t, "sub page", body, `action="`+sub+`"`, `<a href="`+sub+`" aria-current="page">Commander`, `class="nav-sub" aria-current="page"`, `<title>Commandes &lt;i&gt;`)
	lacks(t, "sub page", body, "accueil")
	if code != 200 {
		t.Errorf("sub page: %d", code)
	}
	version := regexp.MustCompile(`name="version" value="([^"]+)"`).FindStringSubmatch(body)[1]
	f := url.Values{"formulaire": {"order"}, "version": {version}, "champ.size": {"3"}}
	if code, _, _ := alice.post(main, f); code != 409 {
		t.Errorf("a form of the other page: %d", code)
	}
	_, body, _ = alice.post(sub, f)
	contains(t, "sent", body, "en cours de traitement", `action="`+sub+`"`)
	e, err := b.st.TakeEntry(ctx, false, b.now())
	b.must(err)
	if e.Path != "orders" || e.Form != "order" {
		t.Errorf("left: %+v", e)
	}
	e.State, e.Message, e.Written = tenant.EntryDone, "Merci", true
	b.must(b.st.EndEntry(ctx, e))
	if _, body, _ := alice.get(sub + "?envoi=" + e.ID); !strings.Contains(body, "Merci") {
		t.Error("the answer is not on its page")
	}
	if _, body, _ := alice.get(main + "?envoi=" + e.ID); strings.Contains(body, "Merci") {
		t.Error("the answer is on another page")
	}
	if code, body, _ := bob.get(sub); code != 404 || strings.Contains(body, "Commandes") {
		t.Errorf("Bob: %d", code)
	}
	if code, _, _ := alice.get(sub + "/nowhere"); code != 404 {
		t.Errorf("unknown path: %d", code)
	}
}

// The block of the home page, and the pages shown as tabs.
func TestExtensionTabsAndHome(t *testing.T) {
	b := newBench(t)
	view := func(text string) map[string]protocol.View {
		return map[string]protocol.View{"fr": {Blocks: []protocol.Block{{Type: "section", Text: "Partie"}, {Type: "text", Text: text}}}}
	}
	b.must(b.st.SavePortalPage(t.Context(), tenant.Page{Extension: "org.exemple.stats", Customer: ref("clientxcms", "1").String(), Label: "Visites", At: b.now(), Views: view("accueil"),
		Home: &tenant.SubPage{Label: "En bref <b>", Views: view("bloc-alice")},
		More: []tenant.SubPage{{Path: "orders", Label: "Commandes", Views: view("x")}, {Path: "detail", Under: "/", Label: "Le détail", Views: view("y")}}}))
	alice, bob := b.as("alice"), b.as("bob")
	const main = "/pages/org.exemple.stats"
	_, body, _ := alice.get("/")
	contains(t, "home", body, "bloc-alice", "En bref &lt;b&gt;", `<h3 class="sub-title">Partie</h3>`, `href="`+main+`">Ouvrir`)
	if strings.Contains(body, main+"/detail") {
		t.Error("a tab is in the menu")
	}
	_, body, _ = alice.get(main + "/detail")
	contains(t, "tab", body, `<a href="`+main+`">Visites</a><a href="`+main+`/detail" aria-current="page">Le détail</a>`, `<h2>Partie</h2>`)
	if _, body, _ = alice.get(main + "/orders"); strings.Contains(body, `class="tabs"`) {
		t.Error("tabs on a page alone")
	}
	if _, body, _ = bob.get("/"); strings.Contains(body, "bloc-alice") {
		t.Error("Bob sees the block of Alice")
	}
}

// Someone who owns two customers only sees the pages of the chosen one.
func TestExtensionPagesFollowTheSpace(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	b.must(b.st.CreateClientAccess(ctx, tenant.Access{ID: "second", Account: "alice", Customer: ref("clientxcms", "3").String(), Rights: tenant.OwnerRights(), CreatedAt: b.now().Add(time.Second)}))
	b.must(b.st.SavePortalPage(ctx, tenant.Page{Extension: "org.exemple.stats", Customer: ref("clientxcms", "3").String(), Label: "Mes visites",
		Views: map[string]protocol.View{"fr": {Blocks: []protocol.Block{{Type: "text", Text: "pour-eve"}}}}, At: b.now()}))
	alice := b.as("alice")
	if code, _, _ := alice.get("/pages/org.exemple.stats"); code != 404 {
		t.Errorf("before the change: %d", code)
	}
	alice.post("/espace", url.Values{"access": {"second"}})
	if _, body, _ := alice.get("/pages/org.exemple.stats"); !strings.Contains(body, "pour-eve") {
		t.Error("after the change")
	}
}

func TestTheme(t *testing.T) {
	b := newBench(t)
	v := b.visitor()
	_, body, _ := v.get("/connexion")
	lacks(t, "default look", body, themePrefix)
	set, err := b.st.PortalSettings(context.Background())
	b.must(err)
	set.Theme = "foret"
	b.must(b.st.SavePortalSettings(context.Background(), set))
	sheet := regexp.MustCompile(`/theme/[a-z]+/[a-z]+\?v=[0-9a-f]+`)
	_, body, _ = v.get("/connexion")
	if code, css, _ := v.get(sheet.FindString(body)); code != 200 || !strings.Contains(css, "--bg:") || !strings.Contains(css, "prefers-color-scheme") {
		t.Errorf("theme: %d %s", code, css)
	}
	// The colour of the hoster is worked out on the surfaces of the theme.
	old := sheet.FindString(body)
	b.must(b.st.SaveBrand(context.Background(), branding.Brand{Color: "#e4572e"}))
	b.srv.Brand.Forget()
	_, body, _ = v.get("/connexion")
	if now := sheet.FindString(body); now == old {
		t.Error("browsers would keep the former colour")
	}
	if strings.Index(body, themePrefix) < strings.Index(body, branding.Prefix+"couleurs.css") {
		t.Error("the theme must come last")
	}
	// The customer's choice wins, on their device.
	alice := b.as("alice")
	_, body, at := alice.get("/affichage/dark?next=/compte")
	if at != "/compte" {
		t.Errorf("led to %s", at)
	}
	contains(t, "chosen", body, "/theme/foret/dark")
	_, body, _ = v.get("/connexion")
	contains(t, "another visitor", body, "/theme/foret/auto")
	for _, p := range []string{"/affichage/x", "/theme/x/dark", "/theme/foret/x"} {
		if code, _, _ := v.get(p); code != 404 {
			t.Errorf("%s: %d", p, code)
		}
	}
	if _, _, at := alice.get("/affichage/light?next=//evil.example"); at != "/" {
		t.Errorf("led to %s", at)
	}
}
