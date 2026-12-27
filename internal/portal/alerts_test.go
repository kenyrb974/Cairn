package portal

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/tenant"
)

func TestUsageAlerts(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	srv := b.withMail()
	disk := func(n float64) {
		b.must(b.st.SaveClientUsage(ctx, tenant.Usage{Customer: ref("clientxcms", "1").String(), Service: serviceID("100"), At: b.now(), Disk: &n, ExpiresAt: b.now().Add(tenant.UsageTTL)}))
	}
	round := func() {
		t.Helper()
		b.must(b.srv.WatchUsage(ctx))
		b.must(b.srv.MailNews(ctx))
	}
	alice, bob := b.as("alice"), b.as("bob")
	page := "/statistiques/" + serviceID("100")
	disk(50)

	_, body, _ := alice.get(page)
	lacks(t, "off", body, "Me prévenir")
	if code, _, _ := alice.post(page+"/alertes", url.Values{"disk": {"80"}}); code != 404 {
		t.Errorf("off: %d", code)
	}
	set, err := b.st.PortalSettings(ctx)
	b.must(err)
	set.UsageAlerts = true
	b.must(b.st.SavePortalSettings(ctx, set))

	if code, _, _ := bob.post(page+"/alertes", url.Values{"disk": {"80"}}); code != 404 {
		t.Errorf("service of another: %d", code)
	}
	_, body, _ = alice.post(page+"/alertes", url.Values{"disk": {"abc"}})
	contains(t, "not a number", body, "Seuil : un nombre")
	_, body, _ = alice.post(page+"/alertes", url.Values{"disk": {"80"}, "cpu": {""}})
	contains(t, "saved", body, "Alertes enregistrées", `name="disk" value="80"`, `name="cpu" value=""`)
	_, body, _ = alice.get("/compte")
	contains(t, "account", body, "Consommation au-dessus de mes seuils")
	b.must(b.st.SetClientMail(ctx, "alice", []string{tenant.MailUsage}, "fr", nil))

	round()
	none(t, "calm", srv)
	disk(85)
	round()
	contains(t, "mail", received(t, srv), "To: alice@example.net")
	_, body, _ = alice.get("/notifications")
	contains(t, "notice", body, "le disque dépasse 80 %", page)
	b.later(5 * time.Minute)
	disk(85)
	round()
	none(t, "still above", srv)
	b.later(5 * time.Minute)
	disk(60)
	round()
	none(t, "over", srv)
	_, body, _ = alice.get("/notifications")
	contains(t, "over", body, "le disque a dépassé 80 %")

	// A person who may no longer see the service is not told about it.
	b.must(b.st.CreateClient(ctx, tenant.Account{ID: "carl", Email: "carl@example.net", Name: "carl", PasswordHash: passwordHash(t), CreatedAt: b.now(),
		UsageAlerts: []tenant.UsageAlert{{Service: serviceID("100"), Limits: map[string]int{tenant.AlertDisk: 20}}}}))
	b.must(b.st.CreateClientAccess(ctx, tenant.Access{ID: "access-carl", Account: "carl", Customer: ref("clientxcms", "1").String(), Parent: "access-alice",
		Rights: tenant.Rights{Sections: []string{tenant.SecServices}}, CreatedAt: b.now()}))
	round()
	if a, _ := b.st.ClientByID(ctx, "carl"); len(a.UsageAlarms) != 0 {
		t.Errorf("without the right: %+v", a.UsageAlarms)
	}
	_, body, _ = b.as("carl").get("/notifications")
	if strings.Contains(body, "le disque") {
		t.Error("shown without the right")
	}
}
