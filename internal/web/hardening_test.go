package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

func fetch(h http.Handler, host, path, peer, forwarded string, form url.Values) *http.Response {
	method, body := http.MethodGet, io.Reader(nil)
	if form != nil {
		method, body = http.MethodPost, strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, "http://"+host+path, body)
	req.RemoteAddr = peer
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "http://"+host)
	}
	if forwarded != "" {
		req.Header.Set("X-Forwarded-For", forwarded)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Result()
}

// Without any account the console shows everything, so only a browser on
// this very machine may read it: not one that comes through a reverse
// proxy, nor a web page that points its own domain at 127.0.0.1.
func TestAnonymousReadingIsLocalOnly(t *testing.T) {
	s, _ := demoServer(t)
	h := handler(t, s)
	for _, host := range []string{"127.0.0.1:8080", "localhost:8080", "[::1]:8080"} {
		if res := fetch(h, host, "/facturation/clients", "127.0.0.1:5000", "", nil); res.StatusCode != 200 {
			t.Errorf("%s: %d, want the local console", host, res.StatusCode)
		}
	}
	if res := fetch(h, "attacker.example", "/facturation/clients", "127.0.0.1:5000", "", nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("foreign Host: %d, want 403", res.StatusCode)
	}
	if res := fetch(h, "127.0.0.1:8080", "/facturation/clients", "203.0.113.9:5000", "", nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("remote visitor: %d, want 403", res.StatusCode)
	}
	s2, _ := demoServer(t)
	s2.BehindTLSProxy = true
	if res := fetch(handler(t, s2), "127.0.0.1:8080", "/facturation/clients", "127.0.0.1:5000", "", nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("behind a reverse proxy: %d, want 403", res.StatusCode)
	}
}

// If the accounts vanish while the console runs (database emptied, restored
// or swapped), it must not open up to everyone.
func TestConsoleStaysClosedWhenAccountsVanish(t *testing.T) {
	s, st := demoServer(t)
	addUser(t, st, "keny", store.RoleAdmin)
	h := handler(t, s)
	if res := fetch(h, "127.0.0.1:8080", "/facturation/clients", "127.0.0.1:5000", "", nil); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("with an account: %d", res.StatusCode)
	}
	s.Store = memory.New()
	if res := fetch(h, "127.0.0.1:8080", "/facturation/clients", "127.0.0.1:5000", "", nil); res.StatusCode == http.StatusOK {
		t.Fatal("console open to everyone once the accounts are gone")
	}
}

var wrong = url.Values{"name": {"keny"}, "password": {"mauvais mot de passe"}}

// Behind a reverse proxy every visitor shares one TCP address: someone
// trying passwords must not lock the others out.
func TestLoginLimitPerClientBehindProxy(t *testing.T) {
	s, st := demoServer(t)
	s.BehindTLSProxy = true
	addUser(t, st, "keny", store.RoleAdmin)
	h := handler(t, s)
	for range 6 {
		fetch(h, "cairn.test", "/connexion", "127.0.0.1:5000", "198.51.100.7", wrong)
	}
	if res := fetch(h, "cairn.test", "/connexion", "127.0.0.1:5000", "198.51.100.7", wrong); res.StatusCode != http.StatusTooManyRequests {
		t.Errorf("attacker: %d, want 429", res.StatusCode)
	}
	// A forged first hop does not give a new allowance: only the address
	// added by our own proxy, the last one, counts.
	if res := fetch(h, "cairn.test", "/connexion", "127.0.0.1:5000", "1.2.3.4, 198.51.100.7", wrong); res.StatusCode != http.StatusTooManyRequests {
		t.Errorf("forged X-Forwarded-For: %d, want 429", res.StatusCode)
	}
	good := url.Values{"name": {"keny"}, "password": {testPassword}}
	if res := fetch(h, "cairn.test", "/connexion", "127.0.0.1:5000", "192.0.2.10", good); res.StatusCode != http.StatusSeeOther {
		t.Errorf("someone else: %d, want a login", res.StatusCode)
	}
}

func TestForwardedForIgnoredWithoutProxy(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "203.0.113.9:1234"
	r.Header.Set("X-Forwarded-For", "1.2.3.4")
	if got := (&Server{}).clientIP(r); got != "203.0.113.9" {
		t.Errorf("direct access: %s", got)
	}
	if got := (&Server{BehindTLSProxy: true}).clientIP(r); got != "1.2.3.4" {
		t.Errorf("behind the proxy: %s", got)
	}
}

// downUsers is a database that stops answering.
type downUsers struct {
	*memory.Store
	down bool
}

func (d *downUsers) UserByName(ctx context.Context, name string) (store.User, error) {
	if d.down {
		return store.User{}, errors.New("no reachable server")
	}
	return d.Store.UserByName(ctx, name)
}

// A short database outage must not log everyone out.
func TestSessionSurvivesDatabaseOutage(t *testing.T) {
	s, st := demoServer(t)
	addUser(t, st, "keny", store.RoleAdmin)
	d := &downUsers{Store: st}
	s.Store = d
	b := &browser{t: t, h: handler(t, s)}
	b.login("keny", testPassword)
	d.down = true
	if res, _ := b.get("/"); res.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("during the outage: %d, want 503", res.StatusCode)
	}
	d.down = false
	if res, _ := b.get("/"); res.StatusCode != http.StatusOK {
		t.Errorf("after the outage: %d, want the session back", res.StatusCode)
	}
}

type pingStore struct {
	*memory.Store
	err error
}

func (p pingStore) Ping(context.Context) error { return p.err }

func TestReadyzFollowsTheDatabase(t *testing.T) {
	for _, err := range []error{nil, errors.New("mongodb://user:s3cret@db down")} {
		s, st := demoServer(t)
		s.Store = pingStore{st, err}
		res := fetch(handler(t, s), "cairn.test", "/readyz", "203.0.113.9:1", "", nil)
		body, _ := io.ReadAll(res.Body)
		if (res.StatusCode == http.StatusOK) != (err == nil) || strings.Contains(string(body), "s3cret") {
			t.Errorf("%v: %d %s", err, res.StatusCode, body)
		}
	}
}

// Stopping Cairn ends the actions under way at their next step, and waits
// for the work left in the background; a panic there is contained.
func TestStopping(t *testing.T) {
	base, stop := context.WithCancel(context.Background())
	s := &Server{Base: base, Logf: func(string, ...any) {}}
	ctx, cancel := s.detached(httptest.NewRequest(http.MethodPost, "/", nil))
	defer cancel()
	if ctx.Err() != nil {
		t.Fatal("stopped too early")
	}
	stop()
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the action does not know Cairn is stopping")
	}
	var done atomic.Bool
	s.background(func() { panic("boom") })
	s.background(func() { time.Sleep(50 * time.Millisecond); done.Store(true) })
	s.Wait(context.Background())
	if !done.Load() {
		t.Error("Wait returned before the end of the background work")
	}
}

func TestDisablingAnAccountListsItsTokens(t *testing.T) {
	_, st, _, h := liveServer(t)
	_, tok, err := store.NewToken("facturier", []string{store.ScopeBilling}, "compta", demoNow, 0)
	if err != nil {
		t.Fatal(err)
	}
	st.CreateToken(context.Background(), tok)
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	_, page := b.get("/systeme/comptes")
	b.do(http.MethodPost, "/systeme/comptes/compta/desactiver", url.Values{"csrf": {csrfRe.FindStringSubmatch(page)[1]}, "confirm": {"compta"}})
	if _, page := b.get("/systeme/comptes"); !strings.Contains(page, "facturier") {
		t.Error("the token left valid is not mentioned")
	}
}
