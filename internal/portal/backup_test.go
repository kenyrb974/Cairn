package portal

import (
	"context"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/tenant"
)

func TestBackups(t *testing.T) {
	b := newBench(t)
	b.srv.patience = 50 * time.Millisecond
	ctx := context.Background()
	inv := inventory(b.now())
	panel := func(id, server string) string {
		target := ref("pterodactyl", server)
		x := core.Backup{Ref: ref("pterodactyl-backups", id), Name: id, CreatedAt: b.now().Add(-time.Minute), Status: core.BackupOK, Target: &target}
		inv.Backups = append(inv.Backups, x)
		return tenant.BackupID(x.Ref)
	}
	mine, his := panel("panel-alice", "10"), panel("panel-bob", "20")
	b.must(b.st.SaveInventory(ctx, inv))
	alice, bob := b.as("alice"), b.as("bob")
	service := "/sauvegardes/" + serviceID("100")
	yes := url.Values{"confirmation": {"oui"}}
	left := func() int {
		list, _ := b.st.ActionsOf(ctx, ref("clientxcms", "1").String())
		return len(list)
	}
	allow := func(make, restore, download bool) {
		set, err := b.st.PortalSettings(ctx)
		b.must(err)
		set.BackupMake, set.BackupRestore, set.BackupDownload = make, restore, download
		b.must(b.st.SavePortalSettings(ctx, set))
	}

	// Off until the hoster allows it.
	_, body, _ := alice.get("/sauvegardes")
	contains(t, "off", body, "panel-alice", "passez par le panneau")
	lacks(t, "off", body, service, "Sauvegarder maintenant")
	alice.post(service, nil)
	alice.post(service+"/"+mine+"/restaurer", yes)
	alice.post(service+"/"+mine+"/telecharger", nil)
	if left() != 0 {
		t.Fatal("not allowed by the hoster, yet left")
	}
	allow(true, true, true)
	_, body, _ = alice.get("/sauvegardes")
	contains(t, "on", body, "Sauvegarder maintenant", `href="`+service+"/"+mine+`"`)
	lacks(t, "on", body, his)

	// Not theirs, or not one the panel can give back.
	s3 := tenant.BackupID(ref("s3", "save-alice-old"))
	for name, path := range map[string]string{"of Bob": service + "/" + his, "of Bob, in his service": "/sauvegardes/" + serviceID("200") + "/" + his, "kept elsewhere": service + "/" + s3} {
		if code, _, _ := alice.get(path); code != 404 {
			t.Errorf("%s: %d", name, code)
		}
		if code, _, _ := alice.post(path+"/restaurer", yes); code != 404 {
			t.Errorf("%s, restore: %d", name, code)
		}
	}
	if code, _, _ := bob.post(service+"/"+mine+"/telecharger", nil); code != 404 {
		t.Errorf("Bob: %d", code)
	}
	_, body, _ = alice.get(service + "/" + mine)
	contains(t, "what a restoration deletes", body, "effacés", ".pteroignore")
	_, body, _ = alice.post(service+"/"+mine+"/restaurer", nil)
	contains(t, "without the tick", body, "Cochez la case")
	if left() != 0 {
		t.Fatal("refused, yet left")
	}

	_, body, _ = alice.post(service, nil)
	contains(t, "making", body, "Sauvegarde en cours", "disabled")
	_, body, _ = alice.post(service+"/"+mine+"/restaurer", yes)
	contains(t, "restore while making", body, "récente ou en cours")
	if e := b.console(tenant.EntryDone, tenant.BackupMade); e.Form != tenant.ActionBackup || e.Account != "alice" {
		t.Errorf("%+v", e)
	}
	_, body, _ = alice.post(service+"/"+mine+"/restaurer", yes)
	contains(t, "restoring", body, "Restauration en cours")
	b.later(2 * time.Hour) // still waited for only if the console took it
	if _, body, _ = b.as("alice").get(service + "/" + mine); left() != 2 {
		t.Error("restore not left")
	}
	contains(t, "nobody took it", body, "suivie jusqu&#39;au bout")

	// Protected: the page says so before the next inventory does.
	alice = b.as("alice")
	_, body, _ = alice.post(service+"/"+his+"/proteger", nil)
	lacks(t, "protect, of Bob", body, "Protégée")
	_, body, _ = alice.get(service + "/" + mine)
	contains(t, "to protect", body, "Protéger cette sauvegarde")
	alice.post(service+"/"+mine+"/proteger", nil)
	if e := b.console(tenant.EntryDone, tenant.BackupLocked); e.Form != tenant.ActionLock || e.Backup != mine {
		t.Errorf("%+v", e)
	}
	_, body, _ = alice.get(service + "/" + mine)
	contains(t, "protected", body, "Protégée", "Retirer la protection")
	_, body, _ = alice.get("/sauvegardes")
	contains(t, "protected, list", body, "Protégée")

	// A link is for who asked, and for a while.
	allow(true, true, true)
	b.must(b.st.CreateClient(ctx, tenant.Account{ID: "carl", Email: "carl@example.net", Name: "carl", PasswordHash: passwordHash(t), CreatedAt: b.now()}))
	b.must(b.st.CreateClientAccess(ctx, tenant.Access{ID: "access-carl", Account: "carl", Customer: ref("clientxcms", "1").String(), Parent: "access-alice",
		Rights: tenant.Rights{AllServices: true, Sections: []string{tenant.SecBackups, tenant.SecBackupDownload}}, CreatedAt: b.now()}))
	alice, carl := b.as("alice"), b.as("carl")
	get, _ := b.token(alice, tenant.SecBackupDownload)
	put, _ := b.token(alice, tenant.SecBackupRestore, tenant.SecBackups)
	api := "/services/" + serviceID("100") + "/backups/" + mine
	code, got := b.call("POST", get, api+"/download", "")
	if code != 202 || got["kind"] != "download" || got["backup"] != mine {
		t.Fatalf("download: %d %v", code, got)
	}
	e, err := b.st.TakeEntry(ctx, true, b.now())
	b.must(err)
	now, until := b.now(), b.now().Add(4*time.Minute)
	e.State, e.Message, e.EndedAt, e.Link, e.LinkUntil = tenant.EntryDone, tenant.BackupLink, &now, "https://node.example.net/?token=secret", &until
	b.must(b.st.EndEntry(ctx, e))
	follow := "/actions/" + fmt.Sprint(got["id"])
	if _, got = b.call("GET", get, follow, ""); got["url"] != e.Link || got["state"] != "done" {
		t.Errorf("link: %v", got)
	}
	if code, _ = b.call("GET", put, follow, ""); code != 404 {
		t.Errorf("a token without that right: %d", code)
	}
	_, body, _ = alice.get(service + "/" + mine)
	contains(t, "link", body, e.Link)
	_, body, _ = carl.get(service + "/" + mine)
	lacks(t, "someone else of the account", body, "token=secret", "/restaurer")
	b.later(5 * time.Minute)
	_, body, _ = alice.get(service + "/" + mine)
	lacks(t, "too late", body, "token=secret")

	if code, got = b.call("POST", put, api+"/restore", `{}`); code != 422 || got["code"] != "not_confirmed" {
		t.Errorf("restore without consent: %d %v", code, got)
	}
	if code, _ = b.call("POST", get, api+"/restore", `{"confirm":true}`); code != 403 {
		t.Errorf("restore with a token to download: %d", code)
	}
	if code, got = b.call("POST", put, api+"/restore", `{"confirm":true}`); code != 202 || got["kind"] != "restore" {
		t.Errorf("restore: %d %v", code, got)
	}
	_, body = b.api(put, "/backups")
	contains(t, "api list", body, `"id":"`+mine+`"`)
}

// The owner exports their whole server; nobody else does.
func TestExportServer(t *testing.T) {
	b := newBench(t)
	b.srv.patience = 50 * time.Millisecond
	ctx := context.Background()
	b.must(b.st.SaveInventory(ctx, inventory(b.now())))
	b.must(b.st.CreateClient(ctx, tenant.Account{ID: "carl", Email: "carl@example.net", Name: "carl", PasswordHash: passwordHash(t), CreatedAt: b.now()}))
	b.must(b.st.CreateClientAccess(ctx, tenant.Access{ID: "access-carl", Account: "carl", Customer: ref("clientxcms", "1").String(), Parent: "access-alice",
		Rights: tenant.Rights{AllServices: true, Sections: []string{tenant.SecBackups, tenant.SecBackupDownload}}, CreatedAt: b.now()}))
	alice, bob, carl := b.as("alice"), b.as("bob"), b.as("carl")
	path := "/sauvegardes/" + serviceID("100") + "/export"
	allow := func(export, download bool) {
		set, err := b.st.PortalSettings(ctx)
		b.must(err)
		set.Export, set.BackupDownload = export, download
		b.must(b.st.SavePortalSettings(ctx, set))
	}
	for name, on := range map[string][2]bool{"off": {false, true}, "without downloads": {true, false}} {
		allow(on[0], on[1])
		_, body, _ := alice.get("/sauvegardes")
		lacks(t, name, body, path)
		if code, _, _ := alice.post(path, nil); code == 200 {
			t.Errorf("%s: %d", name, code)
		}
	}
	allow(true, true)
	for name, who := range map[string]*visitor{"another customer": bob, "a collaborator": carl} {
		if code, _, _ := who.get(path); code != 404 {
			t.Errorf("%s: %d", name, code)
		}
		if code, _, _ := who.post(path, nil); code != 404 {
			t.Errorf("%s: %d", name, code)
		}
	}
	if code, _, _ := alice.post(path+"/telecharger", nil); code != 404 {
		t.Errorf("nothing to download yet: %d", code)
	}
	if list, _ := b.st.ActionsOf(ctx, ref("clientxcms", "1").String()); len(list) != 0 {
		t.Fatalf("left: %+v", list)
	}

	_, body, _ := alice.get("/sauvegardes")
	contains(t, "offered", body, `href="`+path+`"`)
	_, body, _ = alice.post(path, nil)
	contains(t, "going on", body, "Export en cours", "disabled")
	made := b.console(tenant.EntryDone, tenant.ExportPartly)
	if made.Form != tenant.ActionExport || made.Account != "alice" {
		t.Fatalf("%+v", made)
	}
	_, body, _ = alice.get(path)
	contains(t, "made", body, "il manque des bases de données", "Préparer le téléchargement", "banner-warn")
	if _, body, _ = alice.post(path+"/telecharger", nil); true {
		contains(t, "asked for", body, "Téléchargement en préparation")
	}
	e, err := b.st.TakeEntry(ctx, true, b.now())
	b.must(err)
	if e.Form != tenant.ActionDownload || e.Backup != made.ID {
		t.Errorf("%+v", e)
	}
	now, until := b.now(), b.now().Add(4*time.Minute)
	e.State, e.Message, e.EndedAt, e.Link, e.LinkUntil = tenant.EntryDone, tenant.BackupLink, &now, "https://node.example.net/?token=secret", &until
	b.must(b.st.EndEntry(ctx, e))
	_, body, _ = alice.get(path)
	contains(t, "link", body, e.Link)
	b.later(5 * time.Minute)
	_, body, _ = alice.get(path)
	lacks(t, "too late", body, "token=secret")
}
