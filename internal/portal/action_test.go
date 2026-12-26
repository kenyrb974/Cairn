package portal

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

func (b *bench) allowRestart(on bool) {
	b.Helper()
	set, err := b.st.PortalSettings(context.Background())
	b.must(err)
	set.Restart = on
	b.must(b.st.SavePortalSettings(context.Background(), set))
}

// console ends the next action as the console would.
func (b *bench) console(state, message string) tenant.Entry {
	b.Helper()
	e, err := b.st.TakeEntry(context.Background(), true, b.now())
	b.must(err)
	now := b.now()
	e.State, e.Message, e.EndedAt = state, message, &now
	b.must(b.st.EndEntry(context.Background(), e))
	return e
}

func (b *bench) call(method, token, path, body string) (int, map[string]any) {
	b.Helper()
	req, err := http.NewRequest(method, b.http.URL+"/api/v1"+path, strings.NewReader(body))
	b.must(err)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	b.must(err)
	defer res.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		b.Fatalf("%s %s: %d, %v", method, path, res.StatusCode, err)
	}
	if e, ok := out["error"].(map[string]any); ok {
		return res.StatusCode, e
	}
	data, _ := out["data"].(map[string]any)
	return res.StatusCode, data
}

func TestRestart(t *testing.T) {
	b := newBench(t)
	b.srv.patience = 50 * time.Millisecond
	ctx := context.Background()
	alice, bob := b.as("alice"), b.as("bob")
	page := "/services/" + serviceID("100")
	yes := url.Values{"confirmation": {"oui"}}
	none := func(what string) {
		t.Helper()
		if list, _ := b.st.ActionsOf(ctx, ref("clientxcms", "1").String()); len(list) != 0 {
			t.Fatalf("%s: %+v", what, list)
		}
	}

	// Off until the hoster allows it.
	_, body, _ := alice.get(page)
	lacks(t, "off", body, "/redemarrer")
	alice.post(page+"/redemarrer", yes)
	none("not allowed by the hoster")
	b.allowRestart(true)

	_, body, _ = alice.get(page)
	contains(t, "allowed", body, page+"/redemarrer")
	alice.post(page+"/redemarrer", nil)
	none("without the tick")
	if code, _, _ := bob.post(page+"/redemarrer", yes); code != 404 {
		t.Errorf("Bob, the server of Alice: %d", code)
	}
	alice.post("/services/"+serviceID("101")+"/redemarrer", yes)
	none("suspended service without a server")

	// A collaborator needs the right, for this service.
	b.must(b.st.CreateClient(ctx, tenant.Account{ID: "carl", Email: "carl@example.net", Name: "carl", PasswordHash: passwordHash(t), CreatedAt: b.now()}))
	access := tenant.Access{ID: "access-carl", Account: "carl", Customer: ref("clientxcms", "1").String(), Parent: "access-alice",
		Rights: tenant.Rights{AllServices: true, Sections: []string{"services", "statistics", "backups", "protections"}}, CreatedAt: b.now()}
	b.must(b.st.CreateClientAccess(ctx, access))
	carl := b.as("carl")
	_, body, _ = carl.get(page)
	lacks(t, "reads only", body, "/redemarrer")
	if code, _, _ := carl.post(page+"/redemarrer", yes); code != 403 {
		t.Errorf("reads only: %d", code)
	}
	none("collaborator who reads only")

	_, body, _ = alice.post(page+"/redemarrer", yes)
	contains(t, "sent", body, "Redémarrage en cours")
	alice.post(page+"/redemarrer", yes)
	e := b.console(tenant.EntryDone, tenant.RestartSeen)
	if e.Account != "alice" || e.Access != "access-alice" || e.Service != serviceID("100") || e.Customer != ref("clientxcms", "1").String() {
		t.Errorf("left: %+v", e)
	}
	if _, err := b.st.TakeEntry(ctx, true, b.now()); err == nil {
		t.Error("asked twice in a row, left twice")
	}
	_, body, _ = alice.get(page)
	contains(t, "done", body, "a redémarré", "banner-ok")
	_, body, _ = alice.post(page+"/redemarrer", yes)
	contains(t, "too soon", body, "cinq minutes")
	b.later(6 * time.Minute)
	alice.post(page+"/redemarrer", yes)
	b.console(tenant.EntryFailed, tenant.RestartFailed)
	alice.get("/langue/en")
	_, body, _ = alice.get(page)
	contains(t, "failed", body, "could not be done", "banner-bad")
}

func TestAPIActions(t *testing.T) {
	b := newBench(t)
	alice, bob := b.as("alice"), b.as("bob")
	// Only what the hoster allows is offered to a token.
	_, body, _ := alice.get("/compte")
	lacks(t, "off", body, `value="restart"`, `value="pages"`)
	b.allowRestart(true)
	_, body, _ = alice.get("/compte")
	contains(t, "on", body, `value="restart"`)

	reads, _ := b.token(alice, "services")
	acts, _ := b.token(alice, "restart")
	bobs, _ := b.token(bob, "services", "restart")
	path := "/services/" + serviceID("100") + "/restart"
	for name, c := range map[string]struct {
		token, path string
		code        int
	}{
		"no token":            {"x", path, 401},
		"reads only":          {reads, path, 403},
		"of another customer": {bobs, path, 404},
		"unknown":             {acts, "/services/0/restart", 404},
		"suspended":           {acts, "/services/" + serviceID("101") + "/restart", 409},
	} {
		if code, _ := b.call("POST", c.token, c.path, ""); code != c.code {
			t.Errorf("%s: %d", name, code)
		}
	}
	code, got := b.call("POST", acts, path, "")
	if code != 202 || got["state"] != "waiting" || got["kind"] != "restart" || got["service"] != serviceID("100") {
		t.Fatalf("restart: %d %v", code, got)
	}
	follow := "/actions/" + fmt.Sprint(got["id"])
	if code, e := b.call("POST", acts, path, ""); code != 429 || e["code"] != "too_soon" {
		t.Errorf("twice: %d %v", code, e)
	}
	for name, token := range map[string]string{"another customer": bobs, "reads only": reads} {
		if code, _ := b.call("GET", token, follow, ""); code != 404 {
			t.Errorf("followed by %s: %d", name, code)
		}
	}
	b.console(tenant.EntryDone, tenant.RestartSeen)
	if code, got = b.call("GET", acts, follow, ""); code != 200 || got["state"] != "done" || got["message"] != tenant.RestartSeen || got["ended_at"] == nil {
		t.Errorf("done: %d %v", code, got)
	}
	b.allowRestart(false)
	b.later(6 * time.Minute)
	if code, _ := b.call("POST", acts, path, ""); code != 409 {
		t.Errorf("taken back by the hoster: %d", code)
	}
}

// Pages of extensions by the API: the owner's only, with the same form.
func TestAPIPages(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	view := protocol.View{Title: "Commande", Blocks: []protocol.Block{{Type: "form", Form: &protocol.Form{Name: "order", Button: "Go", Confirm: "Je confirme", Fields: []protocol.Field{
		{Name: "size", Label: "Taille", Type: "number", Required: true}, {Name: "gift", Label: "Cadeau", Type: "checkbox"}, {Name: "secret", Type: "hidden", Value: "s3cr3t"}}}}}}
	b.must(b.st.SavePortalPage(ctx, tenant.Page{Extension: "org.exemple.stats", Customer: ref("clientxcms", "1").String(), Label: "Mes visites",
		Views: map[string]protocol.View{"fr": {}, "en": {}}, At: b.now(), More: []tenant.SubPage{{Path: "orders/new", Label: "Commander", Views: map[string]protocol.View{"fr": view, "en": view}}}}))
	alice, bob := b.as("alice"), b.as("bob")
	mine, _ := b.token(alice, "pages")
	reads, _ := b.token(alice, "services")
	bobs, _ := b.token(bob, "pages")

	if code, body := b.api(mine, "/pages"); code != 200 || !strings.Contains(body, `"id":"org.exemple.stats"`) || !strings.Contains(body, `"pages":[{"path":"orders/new","label":"Commander"}]`) {
		t.Errorf("list: %d %s", code, body)
	}
	if _, body := b.api(bobs, "/pages"); strings.Contains(body, "org.exemple") {
		t.Errorf("list of Bob: %s", body)
	}
	const page, form = "/pages/org.exemple.stats?path=orders/new", "/pages/org.exemple.stats/forms/order?path=orders/new"
	if code, _ := b.api(reads, page); code != 403 {
		t.Errorf("token without the right: %d", code)
	}
	if code, _ := b.api(bobs, page); code != 404 {
		t.Errorf("Bob: %d", code)
	}
	_, body := b.api(mine, page)
	contains(t, "page", body, "Taille")
	lacks(t, "page", body, "s3cr3t")
	_, got := b.call("GET", mine, page, "")
	version := got["versions"].(map[string]any)["order"]
	send := func(values string, confirm bool) (int, map[string]any) {
		return b.call("POST", mine, form, fmt.Sprintf(`{"version":%q,"values":%s,"confirm":%t}`, version, values, confirm))
	}
	for name, c := range map[string]struct {
		values  string
		confirm bool
		code    int
	}{
		"hidden field":      {`{"size":3,"secret":"x"}`, true, 400},
		"unknown field":     {`{"size":3,"x":"x"}`, true, 400},
		"text in a tick":    {`{"size":3,"gift":"false"}`, true, 400},
		"list":              {`{"size":[3]}`, true, 400},
		"not a number":      {`{"size":"big"}`, true, 422},
		"without agreement": {`{"size":3}`, false, 422},
	} {
		if code, e := send(c.values, c.confirm); code != c.code {
			t.Errorf("%s: %d %v", name, code, e)
		}
	}
	if code, _ := b.call("POST", mine, form, `{"version":"0","values":{"size":3},"confirm":true}`); code != 409 {
		t.Errorf("another version: %d", code)
	}
	if code, _ := b.call("POST", bobs, form, `{}`); code != 404 {
		t.Errorf("form for Bob: %d", code)
	}
	if _, err := b.st.TakeEntry(ctx, false, b.now()); err == nil {
		t.Fatal("something was left")
	}
	if code, _ := b.call("POST", mine, "/pages/org.exemple.stats/forms/order", `{}`); code != 404 {
		t.Errorf("form of another page: %d", code)
	}
	code, got := send(`{"size":3,"gift":false}`, true)
	if code != 202 || got["kind"] != "form" {
		t.Fatalf("sent: %d %v", code, got)
	}
	e, err := b.st.TakeEntry(ctx, false, b.now())
	b.must(err)
	if e.Path != "orders/new" || e.Values["size"] != "3" || e.Values["gift"] != "" || e.Values["secret"] != "s3cr3t" {
		t.Errorf("left: %+v", e)
	}
	e.State, e.Written, e.Errors = tenant.EntryDone, true, map[string]string{"size": "Trop grand"}
	b.must(b.st.EndEntry(ctx, e))
	follow := "/actions/" + e.ID
	if code, got = b.call("GET", mine, follow, ""); code != 200 || got["state"] != "failed" || got["fields"].(map[string]any)["size"] != "Trop grand" {
		t.Errorf("refused by the extension: %d %v", code, got)
	}
	for _, token := range []string{reads, bobs} {
		if code, _ := b.call("GET", token, follow, ""); code != 404 {
			t.Errorf("followed by another: %d", code)
		}
	}
	// No longer an owner's access: nothing more.
	b.must(b.st.RevokeClientAccess(ctx, "access-alice", b.now()))
	if code, _ := b.call("GET", mine, page, ""); code != 401 {
		t.Errorf("revoked: %d", code)
	}
}
