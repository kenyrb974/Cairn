package portal

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/mailer/mailertest"
	"github.com/kenyrb974/cairn/internal/tenant"
)

func (b *bench) withMail() *mailertest.Server {
	b.Helper()
	srv := mailertest.New()
	b.Cleanup(srv.Close)
	set, err := b.st.PortalSettings(context.Background())
	b.must(err)
	set.Mail = &tenant.Mail{Server: srv.Addr, From: "aide@example.com"}
	b.must(b.st.SavePortalSettings(context.Background(), set))
	return srv
}

func received(t *testing.T, srv *mailertest.Server) string {
	t.Helper()
	select {
	case m := <-srv.Got:
		return m
	case <-time.After(10 * time.Second):
		t.Fatal("no e-mail")
		return ""
	}
}

func none(t *testing.T, what string, srv *mailertest.Server) {
	t.Helper()
	select {
	case m := <-srv.Got:
		t.Errorf("%s: an e-mail left: %s", what, m)
	case <-time.After(200 * time.Millisecond):
	}
}

var resetLink = regexp.MustCompile(`/nouveau-mot-de-passe/[A-Za-z0-9_-]+`)

func TestForgottenPassword(t *testing.T) {
	b := newBench(t)
	v := b.visitor()
	ask := func(email string) string {
		t.Helper()
		_, body, _ := v.do("POST", "/mot-de-passe-oublie", url.Values{"email": {email}}, nil)
		return body
	}
	if code, _, _ := v.get("/mot-de-passe-oublie"); code != 404 {
		t.Errorf("without a mail server: %d", code)
	}
	_, body, _ := v.get("/connexion")
	lacks(t, "sign-in", body, "/mot-de-passe-oublie")
	srv := b.withMail()
	_, body, _ = v.get("/connexion")
	contains(t, "sign-in", body, "/mot-de-passe-oublie")

	if ask("alice@example.net") != ask("nobody@example.net") {
		t.Error("the answer tells which addresses have an account")
	}
	mail := received(t, srv)
	contains(t, "mail", mail, "To: alice@example.net", b.http.URL+"/nouveau-mot-de-passe/")
	none(t, "unknown address", srv)
	link := resetLink.FindString(mail)

	old := b.as("alice")
	if code, _, _ := v.get(link); code != 200 {
		t.Fatalf("link: %d", code)
	}
	if code, _, _ := v.do("POST", link, url.Values{"new": {"short"}, "again": {"short"}}, nil); code != 422 {
		t.Errorf("short password: %d", code)
	}
	if code, _, _ := v.do("POST", link, url.Values{"new": {"a brand new password"}, "again": {"a brand new password"}}, nil); code != 200 {
		t.Errorf("new password: %d", code)
	}
	if v.in() || old.in() {
		t.Error("the link signs in, or the old sessions stay")
	}
	if v.login("alice@example.net", "a brand new password"); !v.in() {
		t.Error("the new password does not work")
	}
	if code, _, _ := v.do("POST", link, url.Values{"new": {"yet another password"}, "again": {"yet another password"}}, nil); code != 404 {
		t.Errorf("link used twice: %d", code)
	}

	// An hour, and only as it was made.
	ask("bob@example.net")
	link = resetLink.FindString(received(t, srv))
	for _, bad := range []string{link[:len(link)-1], link + "A", strings.Replace(link, "passe/", "passe/A", 1), "/nouveau-mot-de-passe/x"} {
		if code, _, _ := v.get(bad); code != 404 {
			t.Errorf("altered link: %d", code)
		}
	}
	b.later(resetTTL)
	if code, _, _ := v.get(link); code != 404 {
		t.Errorf("after an hour: %d", code)
	}

	// Nobody's mailbox is flooded.
	b.later(24 * time.Hour)
	for range 6 {
		ask("bob@example.net")
	}
	for range 3 {
		received(t, srv)
	}
	none(t, "fourth request", srv)

	// Without a password to change, the letter says how to sign in.
	b.must(b.st.CreateClient(context.Background(), tenant.Account{ID: "carol", Email: "carol@example.net", Name: "Carol"}))
	ask("carol@example.net")
	if mail := received(t, srv); resetLink.MatchString(mail) || !strings.Contains(mail, "/connexion") {
		t.Errorf("external sign-in only: %s", mail)
	}
}

func TestResetKeepsTheSecondFactor(t *testing.T) {
	b := newBench(t)
	srv := b.withMail()
	b.as("alice").secured()
	v := b.visitor()
	v.do("POST", "/mot-de-passe-oublie", url.Values{"email": {"alice@example.net"}}, nil)
	link := resetLink.FindString(received(t, srv))
	v.do("POST", link, url.Values{"new": {"a brand new password"}, "again": {"a brand new password"}}, nil)
	_, body, _ := v.login("alice@example.net", "a brand new password")
	if !challengeField.MatchString(body) || v.in() {
		t.Error("a mailbox alone opens an account with a second factor")
	}
}

func TestInvitationByMail(t *testing.T) {
	b := newBench(t)
	srv := b.withMail()
	alice := b.as("alice")
	invite := func(email string) string {
		_, body, _ := alice.post("/collaborateurs", url.Values{"email": {email}, "scope": {"all"}, "section": {tenant.SecServices}})
		return body
	}
	contains(t, "sent", invite("dev@example.org"), "Invitation envoyée à dev@example.org", "/invitation/")
	contains(t, "mail", received(t, srv), "To: dev@example.org", b.http.URL+"/invitation/")
	srv.Refuse(true)
	contains(t, "refused by the server", invite("ops@example.org"), "Invitation prête pour ops@example.org", "/invitation/")
}

func TestNewsByMail(t *testing.T) {
	b := newBench(t)
	srv := b.withMail()
	ctx := context.Background()
	alice := b.as("alice")
	b.must(b.srv.MailNews(ctx))
	none(t, "nobody asked", srv)
	alice.post("/compte/mail", url.Values{"kind": {tenant.MailServices, "unknown"}})
	acc, err := b.st.ClientByID(ctx, "alice")
	b.must(err)
	if len(acc.MailKinds) != 1 || len(acc.MailedKeys) == 0 {
		t.Fatalf("choice: %+v", acc)
	}
	b.must(b.srv.MailNews(ctx))
	none(t, "nothing new since the choice", srv)

	change := func(f func(*core.Inventory)) {
		t.Helper()
		b.later(time.Hour)
		inv := inventory(b.now())
		f(inv)
		b.must(b.st.SaveInventory(ctx, inv))
	}
	suspend := func(inv *core.Inventory) {
		inv.Services[0].Status, inv.Services[2].Status = core.StatusSuspended, core.StatusSuspended
		inv.Backups[0].CreatedAt = b.now()
	}
	change(suspend)
	srv.Refuse(true)
	if b.srv.MailNews(ctx) == nil {
		t.Error("a refused message is not told")
	}
	srv.Refuse(false)
	b.must(b.srv.MailNews(ctx))
	mail := received(t, srv)
	contains(t, "news", mail, "To: alice@example.net", "mc-alice est suspendu", "/compte")
	lacks(t, "news", mail, "mc-bob", "sauvegarde")
	b.must(b.srv.MailNews(ctx))
	none(t, "sent already", srv)

	// Bob asked for nothing; an access that was removed gets nothing more.
	alice.post("/compte/mail", url.Values{"kind": {tenant.MailServices, tenant.MailBackups, tenant.MailNews}})
	b.must(b.st.RevokeClientAccess(ctx, "access-alice", b.now()))
	change(func(inv *core.Inventory) { inv.Services[0].Status = core.StatusExpired })
	b.must(b.srv.MailNews(ctx))
	none(t, "no access any more", srv)
}

func TestLettersHoldTheirLines(t *testing.T) {
	l := tenant.Settings{}.Letter(tenant.LetterNews, "fr", "Chez\nMoi", map[string]string{"lien": "https://p", "compte": "https://c"}, "a\nhttps://evil.example")
	if strings.Contains(l.Subject, "\n") || strings.Contains(l.Text, "\nhttps://evil.example") {
		t.Errorf("%q", l)
	}
}
