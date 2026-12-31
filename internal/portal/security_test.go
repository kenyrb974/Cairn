package portal

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/tenant"
)

const (
	onWindows = "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:140.0) Gecko/20100101 Firefox/140.0"
	onPhone   = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1"
)

func (b *bench) watch(on bool) {
	b.Helper()
	set, err := b.st.PortalSettings(context.Background())
	b.must(err)
	set.Security = on
	b.must(b.st.SavePortalSettings(context.Background(), set))
}

// loginFrom signs in with a browser.
func (b *bench) loginFrom(name, pw, agent string) *visitor {
	v := b.visitor()
	v.do("POST", "/connexion", url.Values{"email": {name + "@example.net"}, "password": {pw}}, func(r *http.Request) { r.Header.Set("User-Agent", agent) })
	return v
}

var sessionID = regexp.MustCompile(`name="session" value="([0-9a-f]+)"`)

func TestSecurityPage(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	first := b.loginFrom("alice", password, onWindows)
	b.loginFrom("alice", "wrong", onPhone)
	if code, body, _ := first.get("/securite"); code != http.StatusNotFound || strings.Contains(body, `href="/securite"`) {
		t.Errorf("shown before the hoster wants it: %d", code)
	}
	if a, _ := b.st.ClientByID(ctx, "alice"); len(a.Logins)+len(a.RefusedLogins) > 0 {
		t.Error("written down before the hoster wants it")
	}

	b.watch(true)
	first = b.loginFrom("alice", password, onWindows)
	phone := b.loginFrom("alice", password, onPhone)
	b.loginFrom("alice", "wrong", "curl/8.0")
	bob := b.loginFrom("bob", password, onWindows)
	code, body, _ := phone.get("/securite")
	if code != http.StatusOK {
		t.Fatal(code)
	}
	contains(t, "page", body, "Firefox, Windows", "Safari, iPhone", "curl", "127.0.0.1", "Cet appareil", `href="/securite"`)

	// Bob's session cannot be closed from here, nor one's own by mistake.
	_, theirs, _ := first.get("/securite")
	list, err := b.st.ClientSessions(ctx, "bob")
	b.must(err)
	phone.post("/securite/sessions", url.Values{"session": {rowID(list[0].Hash)}})
	if !bob.in() {
		t.Fatal("a customer closed the session of another")
	}
	if strings.Contains(body, list[0].Hash) {
		t.Error("the page holds the key of a session")
	}
	// Seen from the first device, the phone and an older session are listed.
	if n := len(sessionID.FindAllString(theirs, -1)); n != 2 {
		t.Fatalf("%d other sessions", n)
	}
	sessions, err := b.st.ClientSessions(ctx, "alice")
	b.must(err)
	for _, x := range sessions {
		if x.Device == "Safari, iPhone" {
			first.post("/securite/sessions", url.Values{"session": {rowID(x.Hash)}})
		}
	}
	if phone.in() || !first.in() {
		t.Error("not the right session was closed")
	}
	phone = b.loginFrom("alice", password, onPhone)
	if _, body, _ = first.post("/securite/sessions", url.Values{"others": {"1"}}); !strings.Contains(body, "Vos autres sessions sont fermées") || phone.in() || !first.in() || !bob.in() {
		t.Error("closing the others")
	}

	b.later(tenant.LoginTTL + time.Hour)
	b.must(b.st.ForgetClientLogins(ctx, b.now().Add(-tenant.LoginTTL)))
	if a, _ := b.st.ClientByID(ctx, "alice"); len(a.Logins)+len(a.RefusedLogins) > 0 {
		t.Error("kept longer than said")
	}
}

// Someone guessing passwords does not hide the real sign-ins.
func TestRefusedLoginsAreApart(t *testing.T) {
	b := newBench(t)
	at := b.now()
	b.must(b.st.AddClientLogin(t.Context(), "alice", tenant.Login{At: at, How: tenant.LoginPassword, Device: "real"}))
	for i := range 50 {
		b.must(b.st.AddClientLogin(t.Context(), "alice", tenant.Login{At: at.Add(time.Duration(i) * time.Second), How: tenant.LoginPassword, Refused: true}))
	}
	a, err := b.st.ClientByID(t.Context(), "alice")
	b.must(err)
	if len(a.Logins) != 1 || len(a.RefusedLogins) != tenant.MaxRefused {
		t.Errorf("%d and %d", len(a.Logins), len(a.RefusedLogins))
	}
}

func TestNewDeviceMail(t *testing.T) {
	b := newBench(t)
	b.watch(true)
	srv := b.withMail()
	b.srv.Loc = time.FixedZone("CET", 3600)
	b.must(b.st.SetClientMail(t.Context(), "alice", []string{tenant.MailSecurity}, "fr", nil))
	b.loginFrom("alice", password, onWindows)
	none(t, "the first sign-in kept", srv)
	b.loginFrom("alice", password, onWindows)
	none(t, "the same device", srv)
	b.loginFrom("alice", "wrong", onPhone)
	none(t, "a refused attempt", srv)
	b.loginFrom("alice", password, onPhone)
	contains(t, "mail", received(t, srv), "To: alice@example.net", "Safari, iPhone", "/securite", b.now().In(b.srv.Loc).Format("02/01/2006 15:04")+" CET")
	b.loginFrom("bob", password, onWindows)
	b.loginFrom("bob", password, onPhone)
	none(t, "someone who did not ask", srv)
}

func TestTokenLastUse(t *testing.T) {
	b := newBench(t)
	alice := b.as("alice")
	raw, _ := b.token(alice, "services")
	_, body, _ := alice.get("/compte")
	contains(t, "account", body, "Jamais")
	b.api(raw, "/services")
	_, body, _ = alice.get("/compte")
	lacks(t, "account", body, "Jamais")
}
