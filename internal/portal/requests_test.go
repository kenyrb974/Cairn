package portal

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/tenant"
)

func TestRequests(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	alice, bob := b.as("alice"), b.as("bob")
	customer := ref("clientxcms", "1").String()
	form := url.Values{"address": {"https://panel.example.net/server/1a2b3c4d"}, "key": {"k3y"}, "service": {serviceID("100")}, "note": {"Merci"}, "agree": {"1"}}
	with := func(k, v string) url.Values {
		f := cloned(form)
		f.Set(k, v)
		return f
	}
	// Closed until the hoster opens it.
	if code, _, _ := alice.get("/demandes"); code != 404 {
		t.Errorf("closed: %d", code)
	}
	if code, _, _ := alice.post("/demandes", form); code != 404 {
		t.Errorf("closed, sent: %d", code)
	}
	if _, body, _ := alice.get("/services"); strings.Contains(body, "/demandes") {
		t.Error("closed, yet in the menu")
	}
	set, _ := b.st.PortalSettings(ctx)
	set.Requests = true
	b.must(b.st.SavePortalSettings(ctx, set))
	// The console makes the key when it opens them.
	if _, body, _ := alice.get("/services/" + serviceID("100")); !strings.Contains(body, "/demandes?service="+serviceID("100")) {
		t.Error("no button on the service")
	}

	for _, f := range []url.Values{with("address", "http://panel.example.net/server/1a2b3c4d"), with("address", "https://u:p@panel.example.net/a.zip"),
		with("service", serviceID("101")), // no server
		with("service", serviceID("200")), // Bob's
		with("agree", ""), with("note", strings.Repeat("a", 1001))} {
		if code, body, _ := alice.post("/demandes", f); code != 422 || strings.Contains(body, "k3y") {
			t.Errorf("%v: %d", f, code)
		}
	}
	if list, _ := b.st.RequestsOfCustomer(ctx, customer); len(list) != 0 {
		t.Fatalf("%+v", list)
	}

	alice.post("/demandes", form)
	list, _ := b.st.RequestsOfCustomer(ctx, customer)
	if len(list) != 1 || list[0].Service != ref("clientxcms", "100").String() || list[0].From != "panel.example.net" || !secret.Sealed(list[0].Access) {
		t.Fatalf("%+v", list)
	}
	raw, err := b.srv.Box.Open(list[0].Access, list[0].AccessContext())
	if err != nil || !strings.Contains(raw, "k3y") {
		t.Errorf("sealed: %v", err)
	}
	if _, body, _ := alice.get("/demandes"); !strings.Contains(body, "En attente") || !strings.Contains(body, "panel.example.net") || strings.Contains(body, "k3y") || strings.Contains(body, "1a2b3c4d</") {
		t.Error("the list of Alice")
	}

	// Bob sees nothing of it and cannot cancel it; a collaborator neither.
	if _, body, _ := bob.get("/demandes"); strings.Contains(body, "mc-alice") {
		t.Error("Bob sees the request of Alice")
	}
	cancel := "/demandes/" + list[0].ID + "/annuler"
	if code, _, _ := bob.post(cancel, nil); code != 404 {
		t.Errorf("cancelled by Bob: %d", code)
	}
	b.must(b.st.CreateClient(ctx, tenant.Account{ID: "carol", Email: "carol@example.net", Name: "carol", PasswordHash: passwordHash(t)}))
	b.must(b.st.CreateClientAccess(ctx, tenant.Access{ID: "access-carol", Account: "carol", Customer: customer, Parent: "access-alice",
		Rights: tenant.Rights{Sections: tenant.Sections, AllServices: true}, CreatedAt: b.now()}))
	carol := b.as("carol")
	if code, _, _ := carol.get("/demandes"); code != 403 {
		t.Errorf("a collaborator: %d", code)
	}
	if code, _, _ := carol.post(cancel, nil); code != 403 {
		t.Errorf("cancelled by a collaborator: %d", code)
	}

	// By SFTP: checked here, reached by the staff only.
	sftp := func(key, value string) url.Values {
		f := cloned(form)
		f.Set("address", "sftp://me@files.example.net:2022")
		f.Set("key", "s3cr.t")
		if key != "" {
			f.Set(key, value)
		}
		return f
	}
	for _, f := range []url.Values{sftp("address", "sftp://files.example.net"), sftp("address", "sftp://me:s3cr.t@files.example.net"), sftp("key", ""),
		sftp("ssh_key", "s3cr.t"), sftp("host_key", "MD5:00"), sftp("folder", strings.Repeat("a", 501)), sftp("db_address", "sql.example.net"), sftp("pg_address", "mysql://me@sql.example.net/shop")} {
		if code, body, _ := alice.post("/demandes", f); code != 422 || strings.Contains(body, "s3cr.t") {
			t.Errorf("%v: %d", f, code)
		}
	}
	withDB := sftp("folder", "srv/mc")
	withDB.Set("db_address", "mysql://me@sql.example.net/shop")
	withDB.Set("db_password", "db-p.w")
	withDB.Set("pg_address", "postgres://me@sql.example.net/shop")
	withDB.Set("pg_password", "pg-p.w")
	alice.post("/demandes", withDB)
	if list, _ := b.st.RequestsOfCustomer(ctx, customer); len(list) != 2 || list[1].From != "SFTP · files.example.net:2022" {
		t.Errorf("%+v", list)
	} else if raw, err := b.srv.Box.Open(list[1].Access, list[1].AccessContext()); err != nil || !strings.Contains(raw, "s3cr.t") || !strings.Contains(raw, "srv/mc") || !strings.Contains(raw, "db-p.w") || !strings.Contains(raw, "pg-p.w") {
		t.Errorf("sealed: %v", err)
	} else {
		alice.post("/demandes/"+list[1].ID+"/annuler", nil)
	}

	alice.post(cancel, nil)
	if q, _ := b.st.ClientRequest(ctx, list[0].ID); q.State != tenant.RequestCancelled || q.Access != "" {
		t.Errorf("%+v", q)
	}
	if code, _, _ := alice.post(cancel, nil); code != 404 {
		t.Errorf("cancelled twice: %d", code)
	}
	for range 3 {
		alice.post("/demandes", form)
	}
	if code, body, _ := alice.post("/demandes", form); code != 422 || !strings.Contains(body, "plusieurs demandes") {
		t.Errorf("a fourth one: %d", code)
	}
	if q := (tenant.Request{State: tenant.RequestWaiting, CreatedAt: b.now()}); !q.Waiting(b.now()) || q.StateAt(b.now().Add(15*24*time.Hour)) != tenant.RequestExpired {
		t.Error("expiry")
	}
	// Without the key of the portal, nothing is kept in clear.
	b.srv.Box = &secret.Box{}
	if code, body, _ := bob.post("/demandes", url.Values{"address": {"https://x.example.net/a.zip"}, "service": {serviceID("200")}, "agree": {"1"}}); code != 422 || !strings.Contains(body, "pas disponibles") {
		t.Errorf("no key: %d", code)
	}
}

// Each answer of the team is told once, by e-mail to who asked for it.
func TestAnswersAreTold(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	set, _ := b.st.PortalSettings(ctx)
	if set.Offered(tenant.MailRequests) {
		t.Error("offered although nothing can be asked")
	}
	set.Requests, set.Handovers = true, true
	b.must(b.st.SavePortalSettings(ctx, set))
	customer, service := ref("clientxcms", "1").String(), ref("clientxcms", "100").String()
	q := tenant.Request{ID: "one", Customer: customer, Service: service, Name: "mc-alice", From: "x"}
	b.must(tenant.SendRequest(ctx, b.st, q, b.now()))
	q, _ = b.st.ClientRequest(ctx, "one")
	alice, bob := b.as("alice"), b.as("bob")
	seen := func(b *visitor, what string, want bool) {
		t.Helper()
		if _, body, _ := b.get("/notifications"); strings.Contains(body, what) != want {
			t.Errorf("%q: %v", what, !want)
		}
	}
	seen(alice, "votre demande", false)
	from := q.State
	for _, x := range []struct{ state, text string }{{tenant.RequestAccepted, "est acceptée"}, {tenant.RequestDone, "est terminée"}} {
		if ok, err := b.st.CloseClientRequest(ctx, q.Close(x.state, "ops", "", b.now()), from); !ok || err != nil {
			t.Fatal(ok, err)
		}
		from = x.state
		seen(alice, x.text, true)
	}
	seen(alice, "est acceptée", false)
	seen(bob, "votre demande", false)
	b.must(tenant.SendRequest(ctx, b.st, tenant.Request{ID: "two", Customer: customer, Service: service, Name: "mc-alice", From: "x"}, b.now()))
	b.later(tenant.RequestTTL + time.Hour)
	alice = b.as("alice")
	seen(alice, "restée sans réponse", true)
	b.later(noticeKeep)
	alice = b.as("alice")
	seen(alice, "votre demande", false)

	at := b.now()
	b.must(b.st.CreateHandover(ctx, tenant.Handover{ID: "h", Service: service, Name: "mc-alice", From: customer, To: ref("clientxcms", "2").String(), ToName: "Bob", State: tenant.HandoverDone, CreatedAt: at, ClosedAt: &at}))
	seen(alice, "est maintenant à Bob", true)
	bob = b.as("bob")
	seen(bob, "est maintenant à vous", true)
	if mailKind(notice{Kind: requestNotice}) != tenant.MailRequests {
		t.Error("another kind of e-mail")
	}
}
