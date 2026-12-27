package portal

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/tenant"
)

func TestAskForBackup(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	inv := inventory(b.now())
	server, vm := ref("pterodactyl", "10"), ref("s3", "x/vzdump-qemu-10-a.tar.gz")
	away := core.Backup{Ref: ref("s3", "x/away.tar.gz"), Name: "away.tar.gz", CreatedAt: b.now().Add(-time.Hour), Status: core.BackupOK, Target: &server}
	failed, sealed, disk := away, away, away
	failed.Ref.ID, failed.Status = "x/failed.tar.gz", core.BackupFailed
	sealed.Ref.ID, sealed.Encrypted = "x/sealed.tar.gz", true
	disk.Ref, disk.Name = vm, "vzdump-qemu-10-a.tar.gz"
	inv.Backups = append(inv.Backups, away, failed, sealed, disk)
	b.must(b.st.SaveInventory(ctx, inv))
	customer := ref("clientxcms", "1").String()
	page := func(b core.Backup) string { return "/sauvegardes/" + serviceID("100") + "/" + tenant.BackupID(b.Ref) }
	yes := url.Values{"confirmation": {"oui"}, "note": {"Hier, <b>svp</b>"}}

	alice := b.as("alice")
	if code, _, _ := alice.get(page(away)); code != 404 {
		t.Errorf("closed: %d", code)
	}
	if code, _, _ := alice.post(page(away)+"/demander", yes); code != 404 {
		t.Errorf("closed, sent: %d", code)
	}
	set, _ := b.st.PortalSettings(ctx)
	set.BackupRequests = true
	b.must(b.st.SavePortalSettings(ctx, set))
	if _, body, _ := alice.get("/sauvegardes"); !strings.Contains(body, page(away)) || strings.Contains(body, page(failed)) || strings.Contains(body, page(sealed)) || strings.Contains(body, page(disk)) {
		t.Error("the list")
	}
	if _, body, _ := alice.get(page(away)); !strings.Contains(body, "/demander") || strings.Contains(body, "/restaurer") || strings.Contains(body, "/telecharger") {
		t.Error("the page of the backup")
	}
	// It is not one the panel can restore by itself.
	for _, p := range []string{"/restaurer", "/telecharger"} {
		if code, _, _ := alice.post(page(away)+p, yes); code == 200 {
			t.Errorf("%s: %d", p, code)
		}
	}
	for _, x := range []core.Backup{failed, sealed, disk} {
		if code, _, _ := alice.post(page(x)+"/demander", yes); code != 404 {
			t.Errorf("%s: %d", x.Ref.ID, code)
		}
	}
	if _, body, _ := alice.post(page(away)+"/demander", url.Values{}); !strings.Contains(body, "Cochez la case") {
		t.Error("without agreeing")
	}
	if code, _, _ := b.as("bob").post(page(away)+"/demander", yes); code != 404 {
		t.Errorf("Bob: %d", code)
	}
	if list, _ := b.st.RequestsOfCustomer(ctx, customer); len(list) != 0 {
		t.Fatalf("%+v", list)
	}
	if _, body, at := alice.post(page(away)+"/demander", yes); at != "/demandes" || !strings.Contains(body, "away.tar.gz") || strings.Contains(body, `name="address"`) {
		t.Errorf("sent, at %s", at)
	}
	list, _ := b.st.RequestsOfCustomer(ctx, customer)
	if len(list) != 1 || list[0].Backup != tenant.BackupID(away.Ref) || list[0].Service != ref("clientxcms", "100").String() || list[0].Access != "" {
		t.Fatalf("%+v", list)
	}
	if _, body, _ := alice.post(page(away)+"/demander", yes); !strings.Contains(body, "déjà demandé") {
		t.Error("asked twice")
	}
	// The import form stays closed.
	if code, _, _ := alice.post("/demandes", url.Values{"address": {"https://panel.example.net/a.zip"}, "service": {serviceID("100")}, "agree": {"1"}}); code == 200 {
		t.Errorf("an import: %d", code)
	}
	alice.post("/demandes/"+list[0].ID+"/annuler", nil)
	if q, _ := b.st.ClientRequest(ctx, list[0].ID); q.State != tenant.RequestCancelled {
		t.Errorf("%+v", q)
	}
}
