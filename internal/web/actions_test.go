package web

import (
	"bytes"
	"context"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// --- fakes: a billing and a panel that remember their state ------------------------

type fakeSources struct {
	mu        sync.Mutex
	status    map[string]core.ServiceStatus // billing service id -> status
	suspended map[string]bool               // panel server id -> suspended
	propagate bool                          // billing tells the panel
	calls     []string
	started   map[string]time.Time // panel server id -> last start
	noPower   bool                 // no client key on this source
	stuck     bool                 // accepts a restart that never shows
	powerErr  error                // answer to a restart
	readErr   error                // answer to the state of a server
}

func newFakeSources() *fakeSources {
	f := &fakeSources{status: map[string]core.ServiceStatus{}, suspended: map[string]bool{}, started: map[string]time.Time{}, propagate: true}
	for _, s := range demoInventory().Services {
		f.status[s.Ref.ID] = s.Status
	}
	for _, s := range demoInventory().Servers {
		f.suspended[s.Ref.ID] = s.Suspended
	}
	return f
}

type fakeBilling struct{ f *fakeSources }
type fakePanel struct{ f *fakeSources }

var panelOf = map[string]string{"101": "11", "102": "12", "103": "13", "106": "15"}

func (b fakeBilling) set(id string, st core.ServiceStatus, susp bool) error {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	b.f.calls = append(b.f.calls, "billing "+string(st)+" "+id)
	b.f.status[id] = st
	if b.f.propagate {
		b.f.suspended[panelOf[id]] = susp
	}
	return nil
}
func (b fakeBilling) Suspend(_ context.Context, id string) error {
	return b.set(id, core.StatusSuspended, true)
}
func (b fakeBilling) Unsuspend(_ context.Context, id string) error {
	return b.set(id, core.StatusActive, false)
}
func (b fakeBilling) Service(_ context.Context, id string) (core.Service, error) {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	return core.Service{Ref: ref("clientxcms", "main", id), Status: b.f.status[id]}, nil
}
func (b fakeBilling) Name() string { return "clientxcms:main" }
func (b fakeBilling) Payments(context.Context, time.Time) ([]finance.Payment, error) {
	return []finance.Payment{
		{Source: "clientxcms:main", ExternalID: "inv-9001", Date: demoNow.Add(-time.Hour), Amount: 1200, Party: "Alice Martin", Method: "card", Reference: "FAC-9001",
			Services: []string{"clientxcms:main:101"}},
	}, nil
}

func (b fakeBilling) Unpaid(context.Context, *time.Location) ([]finance.OpenInvoice, error) {
	open := func(id, party, ref string, amount finance.Cents, days int) finance.OpenInvoice {
		return finance.OpenInvoice{Source: "clientxcms:main", ExternalID: id, Party: party, Reference: ref, Amount: amount,
			Due: finance.DayIn(demoNow.AddDate(0, 0, days), time.UTC), Services: []string{"clientxcms:main:103"}}
	}
	return []finance.OpenInvoice{
		open("9101", "Chloé Dubois", "FAC-9101", 1600, -34), open("9102", "Chloé Dubois", "FAC-9102", 1600, -4),
		open("9103", "David Petit", "FAC-9103", 1200, -9), open("9104", "Bob Leroy", "FAC-9104", 2400, 6),
	}, nil
}

func (p fakePanel) setSusp(id string, v bool) error {
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	p.f.calls = append(p.f.calls, "panel "+id)
	p.f.suspended[id] = v
	return nil
}
func (p fakePanel) Suspend(_ context.Context, id string) error   { return p.setSusp(id, true) }
func (p fakePanel) Unsuspend(_ context.Context, id string) error { return p.setSusp(id, false) }
func (p fakePanel) Server(_ context.Context, id string) (core.Server, error) {
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	srv := core.Server{Ref: ref("pterodactyl", "eu", id), Suspended: p.f.suspended[id]}
	for _, d := range demoInventory().Servers {
		if d.Ref == srv.Ref {
			srv.Name, srv.UUID = d.Name, d.UUID
		}
	}
	return srv, nil
}

func (p fakePanel) PowerState(_ context.Context, srv core.Server) (core.PowerState, error) {
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	if p.f.noPower {
		return core.PowerState{}, core.ErrNoPower
	}
	if p.f.readErr != nil {
		return core.PowerState{}, p.f.readErr
	}
	up := 26 * time.Hour
	if at, ok := p.f.started[srv.Ref.ID]; ok {
		up = time.Since(at)
	}
	return core.PowerState{State: "running", Uptime: up}, nil
}

func (p fakePanel) Restart(_ context.Context, srv core.Server) error {
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	p.f.calls = append(p.f.calls, "restart "+srv.Ref.ID)
	if p.f.powerErr != nil {
		return p.f.powerErr
	}
	if !p.f.stuck {
		p.f.started[srv.Ref.ID] = time.Now()
	}
	return nil
}

func (f *fakeSources) statusOf(id string) core.ServiceStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status[id]
}

func (f *fakeSources) setStatus(id string, st core.ServiceStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status[id] = st
}

func (f *fakeSources) isSuspended(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.suspended[id]
}

type fakeOperator struct{ f *fakeSources }

func (o fakeOperator) CollectServices(ctx context.Context) *core.Inventory { return o.Collect(ctx) }

func (o fakeOperator) Collect(context.Context) *core.Inventory {
	o.f.mu.Lock()
	defer o.f.mu.Unlock()
	inv := demoInventory()
	inv.CollectedAt = demoNow
	for i := range inv.Services {
		inv.Services[i].Status = o.f.status[inv.Services[i].Ref.ID]
	}
	for i := range inv.Servers {
		inv.Servers[i].Suspended = o.f.suspended[inv.Servers[i].Ref.ID]
	}
	return inv
}

func (o fakeOperator) Adapter(name string) (any, bool) {
	switch name {
	case "main":
		return fakeBilling{o.f}, true
	case "eu":
		return fakePanel{o.f}, true
	}
	return nil, false
}

func (o fakeOperator) PaymentSources() []finance.PaymentSource {
	return []finance.PaymentSource{fakeBilling{o.f}}
}

// --- a browser with a cookie jar -------------------------------------------------------

type browser struct {
	t      *testing.T
	h      http.Handler
	cookie string
	local  bool // on the machine of Cairn
}

func (b *browser) do(method, path string, form url.Values) (*http.Response, string) {
	b.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, "http://cairn.test"+path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "http://cairn.test")
	}
	if b.cookie != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: b.cookie})
	}
	if b.local {
		local(req)
	}
	rec := httptest.NewRecorder()
	b.h.ServeHTTP(rec, req)
	res := rec.Result()
	for _, c := range res.Cookies() {
		if c.Name == sessionCookie {
			b.cookie = c.Value
			if c.MaxAge < 0 {
				b.cookie = ""
			}
		}
	}
	raw, _ := io.ReadAll(res.Body)
	return res, string(raw)
}

func (b *browser) get(path string) (*http.Response, string) { return b.do(http.MethodGet, path, nil) }

var csrfRe = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// post reads the CSRF token from page, then posts the form.
func (b *browser) post(page, path string, form url.Values) (*http.Response, string) {
	b.t.Helper()
	_, html := b.get(page)
	m := csrfRe.FindStringSubmatch(html)
	if m == nil {
		b.t.Fatalf("no CSRF token on %s", page)
	}
	form.Set("csrf", m[1])
	return b.do(http.MethodPost, path, form)
}

func (b *browser) login(name, password string) {
	b.t.Helper()
	res, _ := b.do(http.MethodPost, "/connexion", url.Values{"name": {name}, "password": {password}, "next": {"/"}})
	if res.StatusCode != http.StatusSeeOther || b.cookie == "" {
		b.t.Fatalf("login %s: %d", name, res.StatusCode)
	}
}

const testPassword = "mot de passe de test"

// testHash is the hash of testPassword with the fewest iterations Cairn
// accepts: with -race, the full cost at each login of each test is slow.
var testHash = sync.OnceValue(func() string {
	const iter = 100000
	salt := []byte("0123456789abcdef")
	key, err := pbkdf2.Key(sha256.New, testPassword, salt, iter, 32)
	if err != nil {
		panic(err)
	}
	enc := base64.RawStdEncoding
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", iter, enc.EncodeToString(salt), enc.EncodeToString(key))
})

func addUser(t *testing.T, st *memory.Store, name string, roles ...string) {
	t.Helper()
	roles, err := store.CheckRoles(roles)
	u := store.User{Name: name, Roles: roles, PasswordHash: testHash(), CreatedAt: demoNow, CreatedBy: "test"}
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateUser(context.Background(), u); err != nil {
		t.Fatal(err)
	}
}

func liveServer(t *testing.T) (*Server, *memory.Store, *fakeSources, http.Handler) {
	s, st := demoServer(t)
	f := newFakeSources()
	s.Operator = fakeOperator{f}
	addUser(t, st, "keny", store.RoleAdmin)
	addUser(t, st, "compta", store.RoleBilling)
	addUser(t, st, "ops", store.RoleInfra, store.RoleNetwork)
	return s, st, f, handler(t, s)
}

// --- tests --------------------------------------------------------------------------------

func TestLoginAndSpaces(t *testing.T) {
	_, _, _, h := liveServer(t)
	anon := &browser{t: t, h: h}
	res, _ := anon.get("/facturation/services")
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/connexion?next=") {
		t.Fatalf("anonymous with accounts: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	res, _ = anon.do(http.MethodPost, "/connexion", url.Values{"name": {"keny"}, "password": {"wrong password!"}})
	if res.StatusCode != http.StatusUnauthorized || anon.cookie != "" {
		t.Fatalf("bad password: %d", res.StatusCode)
	}
	if res, _ := anon.get("/static/cairn.css"); res.StatusCode != 200 {
		t.Error("the login page needs the stylesheet")
	}

	compta := &browser{t: t, h: h}
	compta.login("compta", testPassword)
	_, home := compta.get("/")
	if !strings.Contains(home, "/facturation/livre") || strings.Contains(home, `href="/infra/serveurs"`) || strings.Contains(home, "/systeme/comptes") {
		t.Error("the billing account's menu shows other spaces")
	}
	for path, want := range map[string]int{
		"/facturation/services": 200, "/facturation/livre": 200, "/anomalies": 200,
		"/infra/serveurs": 403, "/reseau": 403, "/systeme/journal": 403, "/systeme/comptes": 403,
	} {
		if res, _ := compta.get(path); res.StatusCode != want {
			t.Errorf("compta %s: %d, want %d", path, res.StatusCode, want)
		}
	}
	ops := &browser{t: t, h: h}
	ops.login("ops", testPassword)
	for path, want := range map[string]int{"/infra/nodes": 200, "/reseau": 200, "/facturation/clients": 403, "/facturation/rentabilite": 403} {
		if res, _ := ops.get(path); res.StatusCode != want {
			t.Errorf("ops %s: %d, want %d", path, res.StatusCode, want)
		}
	}
	_, opsHome := ops.get("/")
	if strings.Contains(opsHome, "Finances du mois") {
		t.Error("finance shown to an infra account")
	}

	// Logout ends the session.
	compta.post("/", "/deconnexion", url.Values{})
	if res, _ := compta.get("/facturation/services"); res.StatusCode != http.StatusSeeOther {
		t.Errorf("after logout: %d", res.StatusCode)
	}
}

func TestFormsNeedCSRFAndOrigin(t *testing.T) {
	_, st, _, h := liveServer(t)
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	before, _ := st.ListUsers(context.Background())
	form := url.Values{"name": {"intrus"}, "role": {"admin"}}
	if res, _ := b.do(http.MethodPost, "/systeme/comptes", form); res.StatusCode != http.StatusForbidden {
		t.Errorf("no CSRF token: %d", res.StatusCode)
	}
	// Right token, foreign origin.
	_, page := b.get("/systeme/comptes")
	form.Set("csrf", csrfRe.FindStringSubmatch(page)[1])
	req := httptest.NewRequest(http.MethodPost, "http://cairn.test/systeme/comptes", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://evil.test")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: b.cookie})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("foreign origin: %d", rec.Code)
	}
	after, _ := st.ListUsers(context.Background())
	if len(after) != len(before) {
		t.Fatal("an account was created without CSRF protection")
	}
}

func TestAnonymousConsoleIsReadOnly(t *testing.T) {
	s, _ := demoServer(t)
	s.Operator = fakeOperator{newFakeSources()}
	h := handler(t, s)
	b := &browser{t: t, h: h, local: true}
	if res, _ := b.get("/facturation/services"); res.StatusCode != 200 {
		t.Fatal("no account yet: the console reads")
	}
	res, body := b.get("/facturation/services/" + url.PathEscape("clientxcms:main:101") + "/suspendre")
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body, "cairn user add") {
		t.Errorf("action without account: %d", res.StatusCode)
	}
	res, _ = b.do(http.MethodPost, "/facturation/livre/nouvelle", url.Values{"kind": {"receipt"}})
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("post without account: %d", res.StatusCode)
	}
}

func TestSuspendFromConsole(t *testing.T) {
	_, st, f, h := liveServer(t)
	b := &browser{t: t, h: h}
	b.login("compta", testPassword)
	page := "/facturation/services/" + url.PathEscape("clientxcms:main:101")
	_, plan := b.get(page + "/suspendre")
	if !strings.Contains(plan, "Retape l'identifiant du service") || strings.Contains(plan, "confirm_server") {
		t.Fatalf("plan page (billing only, no panel field):\n%s", plan)
	}

	// Wrong confirmation: nothing happens, back to the plan.
	res, _ := b.post(page+"/suspendre", page+"/suspendre", url.Values{"confirm_service": {"102"}})
	if res.StatusCode != http.StatusSeeOther || len(f.calls) != 0 {
		t.Fatalf("wrong confirmation: %d, calls %v", res.StatusCode, f.calls)
	}
	_, again := b.get(page + "/suspendre")
	if !strings.Contains(again, "Confirmation incorrecte") {
		t.Error("the refusal is not shown")
	}

	res, _ = b.post(page+"/suspendre", page+"/suspendre", url.Values{"confirm_service": {"101"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != page {
		t.Fatalf("suspend: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if f.statusOf("101") != core.StatusSuspended || !f.isSuspended("11") {
		t.Fatalf("not suspended: %v", f.calls)
	}
	inv, err := st.LatestInventory(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(inv.Services, func(x core.Service) bool { return x.Ref.ID == "101" }); i < 0 || inv.Services[i].Status != core.StatusSuspended {
		t.Error("the page after the action shows the state from before")
	}
	_, done := b.get(page)
	if !strings.Contains(done, "Suspension terminée et vérifiée") {
		t.Error("no outcome shown after the action")
	}
	ev, _ := st.ListAudit(context.Background(), store.AuditFilter{Target: "clientxcms:main:101"})
	if len(ev) != 2 || ev[0].Actor != "compta" {
		t.Errorf("audit: %+v", ev)
	}
	// Nothing left to do.
	if res, _ := b.get(page + "/suspendre"); res.StatusCode != http.StatusConflict {
		t.Errorf("second suspend: %d", res.StatusCode)
	}
}

func TestPanelActionNeedsInfraRole(t *testing.T) {
	_, _, f, h := liveServer(t)
	f.propagate = false // the billing does not reach the panel
	page := "/facturation/services/" + url.PathEscape("clientxcms:main:101")

	compta := &browser{t: t, h: h}
	compta.login("compta", testPassword)
	compta.post(page+"/suspendre", page+"/suspendre", url.Values{"confirm_service": {"101"}, "confirm_server": {"11"}})
	if f.isSuspended("11") {
		t.Fatal("a billing account acted on the panel")
	}
	_, body := compta.get(page)
	if !strings.Contains(body, "La facturation est à jour") || !strings.Contains(body, "rôle Technicien") {
		t.Error("partial outcome not explained")
	}

	f.setStatus("101", core.StatusActive)
	admin := &browser{t: t, h: h}
	admin.login("keny", testPassword)
	_, plan := admin.get(page + "/suspendre")
	if !strings.Contains(plan, "confirm_server") {
		t.Fatal("no panel field for an admin")
	}
	admin.post(page+"/suspendre", page+"/suspendre", url.Values{"confirm_service": {"101"}, "confirm_server": {"11"}})
	if !f.isSuspended("11") {
		t.Fatalf("panel not suspended: %v", f.calls)
	}
}

func TestLedgerFromConsole(t *testing.T) {
	_, st, _, h := liveServer(t)
	b := &browser{t: t, h: h}
	b.login("compta", testPassword)
	ctx := context.Background()
	n := func() int { e, _ := st.Entries(ctx, finance.EntryFilter{}); return len(e) }
	start := n()

	res, body := b.post("/facturation/livre/nouvelle", "/facturation/livre/nouvelle", url.Values{"kind": {"receipt"}, "date": {"2026-12-12"},
		"amount": {"abc"}, "party": {"Bob"}, "method": {"card"}, "reference": {"FAC-X"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "montant invalide") || n() != start {
		t.Fatalf("invalid amount: %d", res.StatusCode)
	}
	res, _ = b.post("/facturation/livre/nouvelle", "/facturation/livre/nouvelle", url.Values{"kind": {"receipt"}, "date": {"2026-12-25"},
		"amount": {"10"}, "party": {"Bob"}, "method": {"card"}, "reference": {"FAC-X"}})
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("future date: %d", res.StatusCode)
	}
	res, _ = b.post("/facturation/livre/nouvelle", "/facturation/livre/nouvelle", url.Values{"kind": {"receipt"}, "date": {"2026-12-12"},
		"amount": {"12,50"}, "party": {"Bob Leroy"}, "method": {"transfer"}, "reference": {"FAC-2026-999"}, "node": {"eu1"}})
	if res.StatusCode != http.StatusSeeOther || n() != start+1 {
		t.Fatalf("add: %d", res.StatusCode)
	}
	all, _ := st.Entries(ctx, finance.EntryFilter{})
	last := all[len(all)-1]
	if last.RecordedBy != "compta" || last.Amount != 1250 || last.Source != "manual" {
		t.Errorf("entry: %+v", last)
	}
	if err := finance.Verify(all); err != nil {
		t.Fatal(err)
	}

	seq := strconv.FormatInt(last.Seq, 10)
	cancelPage := "/facturation/livre/" + seq + "/annuler"
	res, body = b.post(cancelPage, cancelPage, url.Values{"reason": {"doublon"}, "confirm": {"1"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "ne correspond pas") {
		t.Fatalf("cancel with wrong number: %d", res.StatusCode)
	}
	res, _ = b.post(cancelPage, cancelPage, url.Values{"reason": {"doublon"}, "confirm": {seq}})
	if res.StatusCode != http.StatusSeeOther || n() != start+2 {
		t.Fatalf("cancel: %d", res.StatusCode)
	}
	_, book := b.get("/facturation/livre?page=3")
	if !strings.Contains(book, "Annulée") {
		t.Error("cancelled entry not marked")
	}
}

func TestImportAndRefreshFromConsole(t *testing.T) {
	_, st, _, h := liveServer(t)
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	ctx := context.Background()
	before, _ := st.Entries(ctx, finance.EntryFilter{})
	b.post("/facturation/livre", "/facturation/import", url.Values{})
	after, _ := st.Entries(ctx, finance.EntryFilter{})
	if len(after) != len(before)+1 || after[len(after)-1].ExternalID != "inv-9001" {
		t.Fatalf("import: %d -> %d", len(before), len(after))
	}
	b.post("/facturation/livre", "/facturation/import", url.Values{})
	if again, _ := st.Entries(ctx, finance.EntryFilter{}); len(again) != len(after) {
		t.Error("import twice must not duplicate")
	}
	res, _ := b.post("/infra/nodes", "/infra/actualiser", url.Values{"back": {"/infra/nodes"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/infra/nodes" {
		t.Fatalf("refresh: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	inv, _ := st.LatestInventory(ctx)
	if !inv.CollectedAt.Equal(demoNow) {
		t.Errorf("inventory not saved: %v", inv.CollectedAt)
	}
	// The redirect target is never another site.
	res, _ = b.post("/infra/nodes", "/infra/actualiser", url.Values{"back": {"//evil.test/x"}})
	if res.Header.Get("Location") != "/" {
		t.Errorf("open redirect: %s", res.Header.Get("Location"))
	}
}

func TestTokensAndAccountsFromConsole(t *testing.T) {
	_, st, _, h := liveServer(t)
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	ctx := context.Background()

	b.post("/systeme/jetons", "/systeme/jetons", url.Values{"name": {"grafana"}, "scope": {"billing", "infra"}, "days": {"30"}})
	_, page := b.get("/systeme/jetons") // the secret was shown on this page, once
	secretRe := regexp.MustCompile(`<code class="secret">(cairn_[^<]+)</code>`)
	m := secretRe.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("token secret not shown")
	}
	if _, again := b.get("/systeme/jetons"); secretRe.MatchString(again) {
		t.Fatal("token secret shown twice")
	}
	if code, _ := apiGet(t, h, m[1], "/api/v1/services"); code != 200 {
		t.Errorf("created token does not work: %d", code)
	}
	id, _, _ := store.ParseToken(m[1])
	b.post("/systeme/jetons", "/systeme/jetons/"+id+"/revoquer", url.Values{})
	if code, _ := apiGet(t, h, m[1], "/api/v1/services"); code != http.StatusUnauthorized {
		t.Errorf("revoked token still works: %d", code)
	}

	b.post("/systeme/comptes", "/systeme/comptes", url.Values{"name": {"support"}, "role": {"network"}})
	_, page = b.get("/systeme/comptes")
	pm := regexp.MustCompile(`<code class="secret">([^<]+)</code>`).FindStringSubmatch(page)
	if pm == nil {
		t.Fatal("initial password not shown")
	}
	sup := &browser{t: t, h: h}
	sup.login("support", pm[1])
	if res, _ := sup.get("/reseau"); res.StatusCode != 200 {
		t.Error("new account cannot read its space")
	}
	// Disabling ends its sessions.
	b.post("/systeme/comptes", "/systeme/comptes/support/desactiver", url.Values{})
	if res, _ := sup.get("/reseau"); res.StatusCode != http.StatusSeeOther {
		t.Errorf("disabled account still in: %d", res.StatusCode)
	}
	// Not on yourself.
	b.post("/systeme/comptes", "/systeme/comptes/keny/desactiver", url.Values{})
	if u, _ := st.UserByName(ctx, "keny"); u.DisabledAt != nil {
		t.Fatal("an admin disabled their own account")
	}

	// Changing my password ends my other sessions, keeps this one.
	other := &browser{t: t, h: h}
	other.login("keny", testPassword)
	res, _ := b.post("/compte", "/compte", url.Values{"current": {testPassword}, "new": {"un nouveau mot de passe"}, "again": {"un nouveau mot de passe"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("password change: %d", res.StatusCode)
	}
	if res, _ := b.get("/systeme/comptes"); res.StatusCode != 200 {
		t.Error("this session should go on")
	}
	if res, _ := other.get("/systeme/comptes"); res.StatusCode != http.StatusSeeOther {
		t.Error("the other session should end")
	}
	ev, _ := st.ListAudit(ctx, store.AuditFilter{})
	seen := map[string]bool{}
	for _, e := range ev {
		seen[e.Action+" "+string(e.Step)] = true
	}
	for _, want := range []string{"token.create done", "token.revoke done", "user.create done", "user.disable done", "user.password done", "login done", "login failed"} {
		if want == "login failed" {
			continue // covered in TestLoginAndSpaces
		}
		if !seen[want] {
			t.Errorf("audit lacks %q", want)
		}
	}
}

func TestLegacyAddressesRedirect(t *testing.T) {
	s, _ := demoServer(t)
	h := handler(t, s)
	for old, want := range map[string]string{
		"/clients":                     "/facturation/clients",
		"/services?status=active":      "/facturation/services?status=active",
		"/serveurs/pterodactyl:eu:12":  "/infra/serveurs/pterodactyl:eu:12",
		"/finance/livre?kind=purchase": "/facturation/livre?kind=purchase",
		"/finance/rapport.csv":         "/facturation/rentabilite.csv",
		"/infrastructure":              "/infra/nodes",
		"/api-docs":                    "/systeme/api",
	} {
		res, _ := get(t, h, old)
		if res.StatusCode != http.StatusMovedPermanently || res.Header.Get("Location") != want {
			t.Errorf("%s: %d %s, want %s", old, res.StatusCode, res.Header.Get("Location"), want)
		}
	}
}

// --- API writes -----------------------------------------------------------------------------

func apiPost(t *testing.T, h http.Handler, token, path string, body any) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s: %v\n%s", path, err, rec.Body.String())
	}
	return rec.Code, out
}

func TestAPIWrites(t *testing.T) {
	_, st, f, h := liveServer(t)
	read := newToken(t, st, store.ScopeBilling)
	write := newToken(t, st, store.ScopeBillingWrite)
	suspend := "/api/v1/services/" + url.PathEscape("clientxcms:main:101") + "/suspend"

	if code, body := apiPost(t, h, read, suspend, actionIn{Confirm: "101"}); code != http.StatusForbidden {
		t.Errorf("read-only token: %d %v", code, body)
	}
	if code, _ := apiPost(t, h, write, suspend, map[string]string{"confirm": "101", "extra": "x"}); code != http.StatusBadRequest {
		t.Errorf("unknown field: %d", code)
	}
	if code, body := apiPost(t, h, write, suspend, actionIn{Confirm: "999"}); code != http.StatusUnprocessableEntity || len(f.calls) != 0 {
		t.Errorf("wrong confirm: %d %v", code, body)
	}
	code, body := apiPost(t, h, write, suspend, actionIn{Confirm: "101"})
	if code != 200 || body["status"] != "done" || f.statusOf("101") != core.StatusSuspended {
		t.Fatalf("suspend: %d %v", code, body)
	}
	if code, body := apiPost(t, h, write, suspend, actionIn{Confirm: "101"}); code != http.StatusConflict || body["error"].(map[string]any)["code"] != "nothing_to_do" {
		t.Errorf("again: %d %v", code, body)
	}
	ev, _ := st.ListAudit(context.Background(), store.AuditFilter{Target: "clientxcms:main:101"})
	if len(ev) == 0 || !strings.HasPrefix(ev[0].Actor, "api:test/") {
		t.Errorf("audit actor: %+v", ev)
	}

	// Plain text bodies are refused (a browser form cannot post JSON cross-site).
	req := httptest.NewRequest(http.MethodPost, "/api/v1/finance/entries", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+write)
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain: %d", rec.Code)
	}

	code, body = apiPost(t, h, write, "/api/v1/finance/entries", entryInput{Kind: "purchase", Date: "2026-12-01", Amount: "49.90",
		Party: "OVHcloud", Method: "card", Reference: "OVH-123", Category: "serveurs"})
	if code != http.StatusCreated || body["recorded_by"] == nil || body["amount"] != "49.90" {
		t.Fatalf("entry: %d %v", code, body)
	}
	seq := int64(body["seq"].(float64))
	path := "/api/v1/finance/entries/" + strconv.FormatInt(seq, 10) + "/cancel"
	if code, _ := apiPost(t, h, write, path, cancelIn{Reason: "erreur", Confirm: "1"}); code != http.StatusUnprocessableEntity {
		t.Errorf("cancel wrong confirm: %d", code)
	}
	if code, body := apiPost(t, h, write, path, cancelIn{Reason: "erreur", Confirm: strconv.FormatInt(seq, 10)}); code != http.StatusCreated || body["amount"] != "-49.90" {
		t.Errorf("cancel: %d %v", code, body)
	}
	if code, body := apiPost(t, h, write, "/api/v1/finance/sync", struct{}{}); code != 200 || len(body["data"].([]any)) != 1 {
		t.Errorf("sync: %d %v", code, body)
	}
	if code, _ := apiPost(t, h, write, "/api/v1/inventory/refresh", struct{}{}); code != http.StatusForbidden {
		t.Errorf("refresh needs infra:write: %d", code)
	}
	infra := newToken(t, st, store.ScopeInfraWrite)
	if code, body := apiPost(t, h, infra, "/api/v1/inventory/refresh", struct{}{}); code != 200 || body["services"].(float64) != 6 {
		t.Errorf("refresh: %d %v", code, body)
	}
}

func TestAPIPanelNeedsInfraWrite(t *testing.T) {
	_, st, f, h := liveServer(t)
	f.propagate = false
	path := "/api/v1/services/" + url.PathEscape("clientxcms:main:101") + "/suspend"
	billing := newToken(t, st, store.ScopeBillingWrite)
	code, body := apiPost(t, h, billing, path, actionIn{Confirm: "101", ConfirmServer: "11"})
	if code != 200 || body["status"] != "billing_only" || f.isSuspended("11") {
		t.Fatalf("billing-only token: %d %v", code, body)
	}
	f.setStatus("101", core.StatusActive)
	both := newToken(t, st, store.ScopeBillingWrite, store.ScopeInfraWrite)
	code, body = apiPost(t, h, both, path, actionIn{Confirm: "101", ConfirmServer: "11"})
	if code != 200 || body["status"] != "done" || !f.isSuspended("11") {
		t.Fatalf("with infra:write: %d %v", code, body)
	}
}
