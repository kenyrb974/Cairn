package portal

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/tenant"
)

func TestMemberRights(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	hers := ref("clientxcms", "1").String()
	b.must(b.st.CreateClient(ctx, tenant.Account{ID: "carl", Email: "carl@example.net", Name: "carl", PasswordHash: passwordHash(t), CreatedAt: b.now()}))
	b.must(b.st.CreateClientAccess(ctx, tenant.Access{ID: "access-carl", Account: "carl", Customer: hers, Parent: "access-alice",
		Rights: tenant.Rights{Services: []string{ref("clientxcms", "100").String()}, Sections: []string{tenant.SecServices, tenant.SecBackups}}, CreatedAt: b.now()}))
	alice, bob, carl := b.as("alice"), b.as("bob"), b.as("carl")
	raw, _ := b.token(carl, tenant.SecServices, tenant.SecBackups)
	page := "/collaborateurs/access-carl"
	form := func(more url.Values) url.Values {
		f := url.Values{"section": {tenant.SecServices}, "scope": {"some"}, "service": {serviceID("101")}, "until": {""}}
		for k, v := range more {
			f[k] = v
		}
		return f
	}
	_, body, _ := alice.get("/collaborateurs")
	contains(t, "list", body, page)
	_, body, _ = alice.get(page)
	contains(t, "page", body, "carl@example.net", `value="backups" checked`, `value="`+serviceID("100")+`" checked`)

	for name, v := range map[string]*visitor{"Bob": bob, "Carl": carl} {
		if code, _, _ := v.get(page); code != 404 && code != 403 {
			t.Errorf("%s: %d", name, code)
		}
		v.post(page, form(nil))
	}
	if code, _, _ := alice.get("/collaborateurs/access-alice"); code != 404 {
		t.Errorf("an owner: %d", code)
	}
	for name, bad := range map[string]url.Values{"nothing": {"section": nil}, "no service": {"service": nil}, "service of another": {"service": {serviceID("200")}},
		"unknown page": {"section": {"admin"}}, "past": {"until": {"2020-01-01"}}, "far": {"until": {"2999-01-01"}}, "not a date": {"until": {"x"}}} {
		if code, _, _ := alice.post(page, form(bad)); code != 422 {
			t.Errorf("%s: %d", name, code)
		}
	}
	if a, _ := b.st.ClientAccess(ctx, "access-carl"); len(a.Sections) != 2 || a.ExpiresAt != nil {
		t.Fatalf("changed: %+v", a)
	}

	last := b.now().AddDate(0, 0, 3).In(b.srv.Loc).Format(time.DateOnly)
	_, body, _ = alice.post(page, form(url.Values{"until": {last}}))
	contains(t, "saved", body, "Droits enregistrés")
	_, body, _ = alice.get(page)
	contains(t, "after", body, `value="`+last+`"`, `value="`+serviceID("101")+`" checked`)
	if code, _, _ := carl.get("/sauvegardes"); code != 403 {
		t.Errorf("a page taken back: %d", code)
	}
	if code, _ := b.api(raw, "/backups"); code != 403 {
		t.Errorf("a page taken back, by the API: %d", code)
	}
	if code, _ := b.api(raw, "/services/"+serviceID("100")); code != 404 {
		t.Errorf("a service taken back, by the API: %d", code)
	}
	b.later(4 * 24 * time.Hour)
	if code, _, _ := b.as("alice").get(page); code != 404 {
		t.Errorf("ended: %d", code)
	}
	if code, _ := b.api(raw, "/services"); code == 200 {
		t.Error("the token outlives the access")
	}
}

func TestNoMembers(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	set, err := b.st.PortalSettings(ctx)
	b.must(err)
	set.NoMembers = true
	b.must(b.st.SavePortalSettings(ctx, set))
	b.must(b.st.CreateClient(ctx, tenant.Account{ID: "carl", Email: "carl@example.net", Name: "carl", PasswordHash: passwordHash(t), CreatedAt: b.now()}))
	b.must(b.st.CreateClientAccess(ctx, tenant.Access{ID: "access-carl", Account: "carl", Customer: ref("clientxcms", "1").String(), Parent: "access-alice",
		Rights: tenant.Rights{AllServices: true, Sections: []string{tenant.SecServices}}, CreatedAt: b.now()}))
	alice := b.as("alice")
	_, body, _ := alice.get("/collaborateurs")
	contains(t, "closed", body, "carl@example.net", "invitations sont fermées", "/collaborateurs/access-carl/retirer")
	lacks(t, "closed", body, "Inviter quelqu", `href="/collaborateurs/access-carl"`)
	if code, _, _ := alice.post("/collaborateurs", url.Values{"email": {"dan@example.net"}, "scope": {"all"}, "section": {"services"}, "days": {"0"}}); code != 404 {
		t.Errorf("invite: %d", code)
	}
	if code, _, _ := alice.get("/collaborateurs/access-carl"); code != 404 {
		t.Errorf("change: %d", code)
	}
	if code, _, _ := b.as("carl").get("/services"); code != 200 {
		t.Errorf("already invited: %d", code)
	}
	alice.post("/collaborateurs/access-carl/retirer", nil)
	if a, _ := b.st.ClientAccess(ctx, "access-carl"); a.RevokedAt == nil {
		t.Error("cannot be removed")
	}
}
