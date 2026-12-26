package portal

import (
	"context"
	"errors"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/webkit"
)

// restart serves the same store with a new process: nothing in memory is
// left. Cookies follow, as they do not look at the port.
func (b *bench) restart(st Store) {
	b.Helper()
	b.srv = &Server{Store: st, Now: b.now, Version: "test", Box: b.srv.Box, Logf: b.Logf}
	h, err := b.srv.Handler()
	b.must(err)
	b.srv.visits, b.srv.logins = webkit.NewLimiter(1000, 100000), webkit.NewLimiter(1000, 100000)
	b.http = httptest.NewServer(h)
	b.Cleanup(b.http.Close)
}

func (v *visitor) in() bool {
	v.b.Helper()
	_, _, at := v.get("/services")
	return at == "/services"
}

func TestSessionsOutliveARestart(t *testing.T) {
	b := newBench(t)
	alice, bob, gone := b.as("alice"), b.as("bob"), b.as("alice")
	gone.post("/deconnexion", url.Values{})
	b.restart(b.st)
	if !alice.in() || !bob.in() || gone.in() {
		t.Error("after a restart: alice and bob should be in, not the one who left")
	}
	_, body, _ := alice.get("/services")
	contains(t, "alice", body, "mc-alice")
	lacks(t, "alice", body, "mc-bob")

	// A form from before the restart still works: its token goes with the cookie.
	if code, body, _ := alice.post("/compte/mot-de-passe", url.Values{"current": {password}, "new": {"another long password"}, "again": {"another long password"}}); code != 200 || !strings.Contains(body, "Mot de passe enregistré") {
		t.Fatalf("password: %d", code)
	}
	b.restart(b.st)
	if !alice.in() {
		t.Error("the session that changed the password ended")
	}
	b.must(b.st.SetClientPassword(context.Background(), "alice", passwordHash(t)))
	if alice.in() {
		t.Error("a password given by the hoster does not end the session")
	}

	// Twelve hours at most, two without a visit, restarts included.
	for range 7 {
		b.later(100 * time.Minute)
		b.restart(b.st)
		if want := b.now().Sub(b.start) < sessionMax; bob.in() != want {
			t.Errorf("after %s: signed in is not %v", b.now().Sub(b.start), want)
		}
	}
	bob = b.as("bob")
	b.later(sessionIdle)
	b.restart(b.st)
	if bob.in() {
		t.Error("an idle session outlived a restart")
	}
}

// oldRights is a store whose MongoDB account was made before the sessions
// were kept, or that stops answering for them.
type oldRights struct {
	Store
	err atomic.Pointer[error]
}

func (o *oldRights) fail(err error) { o.err.Store(&err) }

func (o *oldRights) CreateClientSession(ctx context.Context, s tenant.Session) error {
	if e := o.err.Load(); e != nil && *e != nil {
		return *e
	}
	return o.Store.CreateClientSession(ctx, s)
}

func (o *oldRights) ClientSession(ctx context.Context, h string) (tenant.Session, error) {
	if e := o.err.Load(); e != nil && *e != nil {
		return tenant.Session{}, *e
	}
	return o.Store.ClientSession(ctx, h)
}

func (o *oldRights) DeleteClientSession(ctx context.Context, h string) error {
	if e := o.err.Load(); e != nil && *e != nil {
		return *e
	}
	return o.Store.DeleteClientSession(ctx, h)
}

func TestSessionsWithoutTheRight(t *testing.T) {
	b := newBench(t)
	st := &oldRights{Store: b.st}
	st.fail(tenant.ErrNoSessions)
	b.restart(st)
	alice := b.as("alice")
	if !alice.in() {
		t.Fatal("not signed in")
	}
	if code, _, at := alice.post("/deconnexion", url.Values{}); code != 200 || at != "/connexion" || alice.in() {
		t.Errorf("signing out: %d %s", code, at)
	}

	// Signing out is only said when it is done.
	st.fail(nil)
	alice = b.as("alice")
	csrf := alice.csrf()
	st.fail(errors.New("down"))
	if code, _, _ := alice.do("POST", "/deconnexion", url.Values{"csrf": {csrf}}, nil); code != 503 {
		t.Errorf("database down: %d", code)
	}
	st.fail(nil)
	alice.post("/deconnexion", url.Values{})
	if alice.in() {
		t.Error("still in")
	}
}

func TestStoredSessionSaysNothing(t *testing.T) {
	now := time.Now()
	s := &session{id: "the-cookie", account: "a", csrf: csrfOf("the-cookie"), stamp: tenant.Account{PasswordHash: "the-hash"}.Stamp(), created: now, seen: now}
	r := s.record()
	for _, f := range []string{r.Hash, r.Account, r.Stamp, r.Access, r.Provider} {
		if strings.Contains(f, "the-cookie") || strings.Contains(f, "the-hash") || f == s.csrf {
			t.Errorf("the record holds %q", f)
		}
	}
}

// The button to the panel: that of their own server, and none unless the
// hoster gave the address.
func TestPanelButton(t *testing.T) {
	b := newBench(t)
	alice, page := b.as("alice"), "/services/"+serviceID("100")
	_, body, _ := alice.get(page)
	lacks(t, "no address", body, "/server/", "Gérer le serveur")
	ctx := context.Background()
	set, err := b.st.PortalSettings(ctx)
	b.must(err)
	set.Panels = []tenant.Panel{{Source: "pterodactyl:main", URL: "https://panel.example.com"}}
	b.must(b.st.SavePortalSettings(ctx, set))
	b.later(indexTTL)
	_, body, _ = alice.get(page)
	contains(t, "alice", body, `href="https://panel.example.com/server/aaaaaaaa"`)
	lacks(t, "alice", body, "bbbbbbbb", "aaaaaaaa-259b", "pterodactyl")
	_, body, _ = alice.get("/services/" + serviceID("101")) // no server of its own
	lacks(t, "web-alice", body, "/server/")
}
