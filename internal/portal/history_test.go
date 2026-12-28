package portal

import (
	"context"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/tenant"
)

func TestHistory(t *testing.T) {
	b := newBench(t)
	b.srv.patience = 10 * time.Millisecond
	ctx := context.Background()
	hers := ref("clientxcms", "1").String()
	b.allowRestart(true)
	alice := b.as("alice")
	restart := "/services/" + serviceID("100") + "/redemarrer"
	yes := url.Values{"confirmation": {"oui"}}

	if code, body, _ := alice.get("/historique"); code != 404 {
		t.Errorf("off: %d", code)
	} else {
		lacks(t, "off", body, `href="/historique"`)
	}
	alice.post(restart, yes)
	b.console(tenant.EntryDone, tenant.RestartSeen)
	if l, _ := b.st.ClientEvents(ctx, hers); len(l) != 0 {
		t.Errorf("written down before the hoster wants it: %+v", l)
	}
	set, err := b.st.PortalSettings(ctx)
	b.must(err)
	set.History = true
	b.must(b.st.SavePortalSettings(ctx, set))
	b.later(tenant.EntryTTL)
	alice = b.as("alice")
	bob := b.as("bob")

	alice.post(restart, yes)
	_, body, _ := alice.get("/historique")
	contains(t, "sent", body, "Redémarrage du serveur", "En cours", "alice", `href="/historique"`)
	b.console(tenant.EntryDone, tenant.RestartDown)
	alice.post("/collaborateurs", url.Values{"email": {"dan@example.net"}, "scope": {"all"}, "section": {"services"}, "days": {"0"}})
	raw, _ := b.token(alice, tenant.SecServices, tenant.SecRestart, tenant.SecHistory)
	narrow, _ := b.token(alice, tenant.SecServices)
	b.later(time.Hour)
	if code, _ := b.call("POST", raw, "/services/"+serviceID("100")+"/restart", ""); code != 202 {
		t.Errorf("api restart: %d", code)
	}
	_, body, _ = alice.get("/historique")
	contains(t, "list", body, "pas reparti", "À vérifier", "Collaborateur invité", "dan@example.net", "Jeton d&#39;API créé", "Par un jeton d&#39;API")
	b.later(time.Hour)
	_, body, _ = alice.get("/historique")
	contains(t, "nobody took it", body, "suivie jusqu&#39;au bout")
	lacks(t, "nobody took it", body, "En cours")

	_, body, _ = alice.get("/historique?service=" + serviceID("100"))
	contains(t, "one service", body, "Redémarrage du serveur")
	lacks(t, "one service", body, "dan@example.net</span>")
	if _, body, _ := bob.get("/historique"); true {
		lacks(t, "Bob", body, "dan@example.net", "Redémarrage du serveur")
	}

	// A collaborator reads what was done on their services, nothing else.
	for id, service := range map[string]string{"carl": "100", "dora": "101"} {
		b.must(b.st.CreateClient(ctx, tenant.Account{ID: id, Email: id + "@example.net", Name: id, PasswordHash: passwordHash(t), CreatedAt: b.now()}))
		b.must(b.st.CreateClientAccess(ctx, tenant.Access{ID: "access-" + id, Account: id, Customer: hers, Parent: "access-alice",
			Rights: tenant.Rights{Services: []string{ref("clientxcms", service).String()}, Sections: []string{tenant.SecHistory}}, CreatedAt: b.now()}))
	}
	_, body, _ = b.as("carl").get("/historique")
	contains(t, "carl", body, "Redémarrage du serveur")
	lacks(t, "carl", body, "dan@example.net", "Jeton")
	_, body, _ = b.as("dora").get("/historique")
	contains(t, "dora", body, "Rien pour le moment")

	code, body := b.api(raw, "/history")
	contains(t, "api", body, `"kind":"server.restart"`, `"api":true`, `"about":"dan@example.net"`, `"state":"failed"`)
	if code != 200 {
		t.Errorf("api: %d", code)
	}
	if code, _ := b.api(narrow, "/history"); code != 403 {
		t.Errorf("without the right: %d", code)
	}

	for i := range historyShown + 1 {
		b.must(b.st.AddClientEvent(ctx, tenant.Event{ID: fmt.Sprint(i), Customer: hers, Account: "gone", Kind: tenant.EventToken, About: fmt.Sprintf("token-%d.", i), At: b.now()}))
	}
	_, body, _ = alice.get("/historique")
	contains(t, "first page", body, "Compte supprimé", "token-50.", "page=2", "Plus ancien")
	lacks(t, "first page", body, "token-0.")
	_, body, _ = alice.get("/historique?page=2")
	contains(t, "second page", body, "token-0.", "page=1")
	for _, p := range []string{"-1", "x", "99999999999999999999", "400"} {
		if code, _, _ := alice.get("/historique?page=" + p); code != 200 {
			t.Errorf("page %s: %d", p, code)
		}
	}
}

// A server that was stopped is still stopped once restored: that worked.
func TestRestoreResults(t *testing.T) {
	for message, tone := range map[string]string{tenant.RestoreDone: "ok", tenant.RestoreOff: "ok", tenant.RestoreNotUp: "warn", tenant.RestoreUnsure: "warn"} {
		if got := actionResult(tenant.Entry{State: tenant.EntryDone, Message: message}); got.Tone != tone {
			t.Errorf("%s: %s", message, got.Tone)
		}
	}
	if got := actionResult(tenant.Entry{State: tenant.EntryFailed, Message: tenant.RestoreBroken}); got.Tone != "bad" {
		t.Errorf("broken: %s", got.Tone)
	}
}
