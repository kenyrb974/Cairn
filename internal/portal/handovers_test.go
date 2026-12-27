package portal

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/tenant"
)

var handoverLink = regexp.MustCompile(`/cession/[^<"]+`)

// The conditions of the hoster hold at each step, not only at the first.
func TestHandoverConditions(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	alice := b.as("alice")
	change := func(f func(*tenant.Settings)) {
		t.Helper()
		set, err := b.st.PortalSettings(ctx)
		b.must(err)
		set.Handovers = true
		f(&set)
		b.must(b.st.SavePortalSettings(ctx, set))
	}
	offer := func(service string) (int, string) {
		t.Helper()
		code, body, _ := alice.post("/cessions", url.Values{"service": {serviceID(service)}, "agree": {"1"}})
		return code, body
	}
	change(func(set *tenant.Settings) { set.HandoverPaid = true })
	if code, body := offer("101"); code != 422 || !strings.Contains(body, "régularisez-le") {
		t.Errorf("suspended: %d", code)
	}
	inv := inventory(b.now())
	inv.Services[0].CreatedAt = b.now().AddDate(0, 0, -10)
	b.must(b.st.SaveInventory(ctx, inv))
	b.later(indexTTL)
	change(func(set *tenant.Settings) { set.HandoverDays = 30 })
	if code, body := offer("100"); code != 422 || !strings.Contains(body, "trop récent") {
		t.Errorf("young: %d", code)
	}
	change(func(set *tenant.Settings) { set.HandoverDays = 5 })
	code, body := offer("100")
	link := handoverLink.FindString(body)
	if code != 200 || link == "" {
		t.Fatalf("allowed: %d", code)
	}
	b.later(4 * 24 * time.Hour) // its due date has passed
	alice = b.as("alice")
	bob := b.as("bob")
	if code, _, _ := bob.get(link); code != 404 {
		t.Errorf("overdue, to receive: %d", code)
	}
	change(func(set *tenant.Settings) { set.HandoverPaid = false })
	bob.post(link, url.Values{"access": {"access-bob"}, "agree": {"1"}})
	list, err := b.st.Handovers(ctx, 1)
	b.must(err)
	if list[0].State != tenant.HandoverAccepted {
		t.Fatalf("accept: %+v", list[0])
	}
	change(func(set *tenant.Settings) { set.HandoverPaid = true })
	if code, body, _ := alice.post("/cessions/"+list[0].ID+"/confirmer", url.Values{"to": {list[0].ToBy}}); code != 409 || !strings.Contains(body, "régularisez-le") {
		t.Errorf("overdue, to confirm: %d", code)
	}
}

func TestHandover(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	alice, bob := b.as("alice"), b.as("bob")
	giver, receiver := ref("clientxcms", "1").String(), ref("clientxcms", "2").String()
	form := url.Values{"service": {serviceID("100")}, "agree": {"1"}}
	yes := url.Values{"access": {"access-bob"}, "agree": {"1"}}
	last := func() tenant.Handover {
		t.Helper()
		list, err := b.st.Handovers(ctx, 1)
		if err != nil || len(list) != 1 {
			t.Fatalf("%v, %v", list, err)
		}
		return list[0]
	}
	offer := func() string {
		t.Helper()
		code, body, _ := alice.post("/cessions", form)
		link := handoverLink.FindString(body)
		if code != 200 || link == "" {
			t.Fatalf("offer: %d %s", code, body)
		}
		return link
	}

	// Closed until the hoster opens it.
	if code, _, _ := alice.get("/cessions"); code != 404 {
		t.Errorf("closed: %d", code)
	}
	if code, _, _ := alice.post("/cessions", form); code != 404 {
		t.Errorf("closed, sent: %d", code)
	}
	set, _ := b.st.PortalSettings(ctx)
	set.Handovers = true
	b.must(b.st.SavePortalSettings(ctx, set))

	for _, f := range []url.Values{{"service": {serviceID("200")}, "agree": {"1"}}, {"service": {serviceID("100")}}, {"agree": {"1"}}} {
		if code, _, _ := alice.post("/cessions", f); code != 422 {
			t.Errorf("%v: %d", f, code)
		}
	}
	link := offer()
	if h := last(); h.Service != ref("clientxcms", "100").String() || h.From != giver || strings.Contains(link, h.Hash) || h.State != tenant.HandoverOffered {
		t.Errorf("%+v", h)
	}
	if _, body, _ := alice.get("/cessions"); strings.Contains(body, link) {
		t.Error("the link is shown twice")
	} else if strings.Contains(body, `value="`+serviceID("100")+`"`) || !strings.Contains(body, `value="`+serviceID("101")+`"`) {
		t.Error("the services still to give")
	}
	if code, body, _ := alice.post("/cessions", form); code != 422 || !strings.Contains(body, "déjà en cours pour ce service") {
		t.Errorf("twice the same service: %d", code)
	}

	// A visitor must sign in; the giver cannot receive it themselves.
	if _, _, path := b.visitor().get(link); path != "/connexion" {
		t.Errorf("a stranger reads the link: %s", path)
	}
	if _, body, _ := alice.get(link); strings.Contains(body, `name="access"`) {
		t.Error("Alice may receive her own service")
	}
	if code, _, _ := alice.post(link, url.Values{"access": {"access-alice"}, "agree": {"1"}}); code != 422 {
		t.Errorf("Alice received her own service: %d", code)
	}
	if code, _, _ := bob.get("/cession/nope"); code != 404 {
		t.Errorf("wrong link: %d", code)
	}
	// Bob learns the service and who gives it, nothing more.
	if _, body, _ := bob.get(link); !strings.Contains(body, "mc-alice") || strings.Contains(body, "alice@example.net") || strings.Contains(body, "8.8.4.4:25565") {
		t.Error("the page of the link")
	}
	if _, body, _ := bob.get("/cessions"); strings.Contains(body, "mc-alice") {
		t.Error("Bob sees it before accepting")
	}
	for _, f := range []url.Values{{"access": {"access-bob"}}, {"access": {"access-alice"}, "agree": {"1"}}, {"agree": {"1"}}} {
		if code, _, _ := bob.post(link, f); code != 422 {
			t.Errorf("%v: %d", f, code)
		}
	}

	// A collaborator of Bob cannot accept in his name, nor see the page of Alice.
	b.must(b.st.CreateClient(ctx, tenant.Account{ID: "carol", Email: "carol@example.net", Name: "carol", PasswordHash: passwordHash(t)}))
	b.must(b.st.CreateClientAccess(ctx, tenant.Access{ID: "access-carol", Account: "carol", Customer: receiver, Parent: "access-bob",
		Rights: tenant.Rights{Sections: tenant.Sections, AllServices: true}, CreatedAt: b.now()}))
	carol := b.as("carol")
	if code, _, _ := carol.post(link, url.Values{"access": {"access-carol"}, "agree": {"1"}}); code != 422 {
		t.Errorf("accepted by a collaborator: %d", code)
	}
	if code, _, _ := carol.get("/cessions"); code != 403 {
		t.Errorf("collaborator: %d", code)
	}

	// Nobody confirms before it is accepted.
	id := last().ID
	confirm, cancel := "/cessions/"+id+"/confirmer", "/cessions/"+id+"/annuler"
	if code, _, _ := alice.post(confirm, url.Values{"to": {""}}); code != 409 {
		t.Errorf("confirmed too early: %d", code)
	}
	if code, _, _ := bob.post(cancel, url.Values{}); code != 404 {
		t.Errorf("cancelled by a stranger to it: %d", code)
	}
	if code, body, _ := bob.post(link, yes); code != 200 || !strings.Contains(body, "accepté") {
		t.Errorf("accept: %d", code)
	}
	if code, _, _ := bob.get(link); code != 404 {
		t.Errorf("the link works twice: %d", code)
	}
	if h := last(); h.State != tenant.HandoverAccepted || h.To != receiver || h.ToEmail != "bob@example.net" {
		t.Errorf("%+v", h)
	}
	// Only Alice confirms, and the person she saw.
	if code, _, _ := bob.post(confirm, url.Values{"to": {"bob"}}); code != 404 {
		t.Errorf("confirmed by Bob: %d", code)
	}
	if code, _, _ := alice.post(confirm, url.Values{"to": {"eve"}}); code != 409 {
		t.Errorf("confirmed someone else: %d", code)
	}
	if _, body, _ := alice.get("/notifications"); !strings.Contains(body, "accepte de recevoir") {
		t.Error("Alice is not told")
	}
	if _, body, _ := alice.get("/cessions"); !strings.Contains(body, "bob@example.net") {
		t.Error("Alice cannot check who it is")
	}
	if code, _, _ := alice.post(confirm, url.Values{"to": {"bob"}}); code != 200 || last().State != tenant.HandoverConfirmed {
		t.Errorf("confirm: %d %+v", code, last())
	}
	// Nothing moved: only the staff does it.
	if _, body, _ := bob.get("/services"); strings.Contains(body, "mc-alice") {
		t.Error("Bob already has the service")
	}
	// Either one may still change their mind.
	if code, _, _ := bob.post(cancel, url.Values{}); code != 200 || last().State != tenant.HandoverCancelled {
		t.Errorf("cancel: %d", code)
	}
	if code, _, _ := alice.post(cancel, url.Values{}); code != 409 {
		t.Errorf("cancelled twice: %d", code)
	}

	// A link dies with time, and with the access of who made it.
	link = offer()
	b.later(tenant.HandoverTTL)
	alice, bob = b.as("alice"), b.as("bob")
	if code, _, _ := bob.post(link, yes); code != 404 {
		t.Errorf("expired: %d", code)
	}
	link = offer()
	b.must(b.st.RevokeClientAccess(ctx, "access-alice", b.now().Add(-time.Second)))
	if code, _, _ := bob.post(link, yes); code != 404 {
		t.Errorf("given by a revoked access: %d", code)
	}
}

func TestHandoverLimits(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	send := func(n int, from string) error {
		_, err := tenant.Offer(ctx, b.st, tenant.Handover{Service: from + strings.Repeat("x", n), From: from}, b.now())
		return err
	}
	for i := range 5 {
		b.must(send(i, "a"))
	}
	if err := send(9, "a"); err != tenant.ErrTooManyHandovers {
		t.Errorf("sixth: %v", err)
	}
	b.must(send(0, "b"))
}
