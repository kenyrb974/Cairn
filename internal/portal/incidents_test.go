package portal

import (
	"context"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/status"
	"github.com/kenyrb974/cairn/internal/tenant"
)

func TestIncidents(t *testing.T) {
	b := newBench(t)
	srv := b.withMail()
	ctx := context.Background()
	inv := inventory(b.now())
	inv.Servers[1].NodeID = "node-2"
	inv.Nodes = []core.Node{{Ref: ref("pterodactyl", "node-1"), Name: "wings-secret"}, {Ref: ref("pterodactyl", "node-2"), Name: "other"}}
	inv.VMs = []core.VM{{Ref: ref("proxmox", "qemu/1"), Name: "wings-secret", NodeName: "pve-secret"}}
	inv.Nodes = append(inv.Nodes, core.Node{Ref: ref("proxmox", "node/pve"), Name: "pve-secret"})
	b.must(b.st.SaveInventory(ctx, inv))
	add := func(n status.Notice) {
		n.CreatedAt, n.CreatedBy, n.Public = b.now(), "op-secret", n.Title != "Interne"
		if n.StartsAt.IsZero() {
			n.StartsAt = b.now()
		}
		b.must(b.st.InsertNotice(ctx, n))
	}
	hosts := []string{ref("proxmox", "node/pve").String()}
	alice := b.as("alice")
	if code, body, _ := alice.get("/incidents"); code != 404 {
		t.Errorf("off: %d", code)
	} else {
		lacks(t, "off", body, `href="/incidents"`)
	}
	set, err := b.st.PortalSettings(ctx)
	b.must(err)
	set.Incidents = true
	b.must(b.st.SavePortalSettings(ctx, set))
	b.must(b.st.SetClientMail(ctx, "alice", []string{tenant.MailIncidents}, "fr", nil))
	b.must(b.st.SetClientMail(ctx, "bob", []string{tenant.MailIncidents}, "fr", nil))

	add(status.Notice{ID: "n1", Kind: status.KindIncident, Title: "Panne réseau", Body: "On regarde.", Impact: status.Down, Stage: status.Investigating, Machines: hosts})
	add(status.Notice{ID: "n2", Kind: status.KindIncident, Title: "Interne", Impact: status.Down, Stage: status.Investigating, Machines: hosts})
	add(status.Notice{ID: "n3", Kind: status.KindIncident, Title: "Site lent", Impact: status.Degraded, Stage: status.Investigating})
	end := b.now().Add(50 * time.Hour)
	add(status.Notice{ID: "n4", Kind: status.KindMaintenance, Title: "Disque à changer", StartsAt: b.now().Add(48 * time.Hour), EndsAt: &end, Machines: []string{ref("pterodactyl", "20").String()}})
	_, body, _ := alice.get("/incidents")
	contains(t, "status page private", body, "Aucun incident connu")
	b.must(b.st.SaveStatusPage(ctx, status.Page{Title: "T", Public: true}))
	b.must(b.st.ChangeNotice(ctx, "n1", status.NoticeChange{Update: status.Update{At: b.now(), By: "op-secret", Stage: status.Identified, Body: "Un câble."}}))

	alice, bob := b.as("alice"), b.as("bob")
	secrets := []string{"secret", "Interne", "proxmox", "node-1"}
	_, body, _ = alice.get("/incidents")
	contains(t, "alice", body, "Panne réseau", "Cause identifiée", "Un câble.", "mc-alice")
	lacks(t, "alice", body, append(secrets, "Site lent", "Disque à changer", "web-alice", "mc-bob")...)
	_, body, _ = bob.get("/incidents")
	contains(t, "bob", body, "Disque à changer", "Prévue", "Fin prévue", "mc-bob")
	lacks(t, "bob", body, append(secrets, "Panne réseau", "mc-alice")...)
	_, body, _ = alice.get("/services/" + serviceID("100"))
	contains(t, "service", body, "Panne réseau", "Un câble.")
	_, body, _ = alice.get("/services/" + serviceID("101"))
	lacks(t, "another service", body, "Un câble.")
	_, body, _ = alice.get("/notifications")
	contains(t, "notifications", body, "Panne réseau", "Vos services concernés", "faites votre choix dans", "Site lent", "/incidents#n1")
	_, body, _ = bob.get("/notifications")
	contains(t, "still an announcement", body, "Panne réseau")
	lacks(t, "still an announcement", body, "/incidents#n1", "mc-alice")

	b.must(b.srv.MailNews(ctx))
	first, second := received(t, srv), received(t, srv)
	for _, mail := range []string{first, second} {
		lacks(t, "mail", mail, "Site lent")
	}
	contains(t, "mails", first+second, "mc-alice", "mc-bob")

	raw, _ := b.token(alice, tenant.SecServices)
	code, body := b.api(raw, "/incidents")
	contains(t, "api", body, `"title":"Panne réseau"`, `"stage":"identified"`, `"open":true`, `"services":["`+serviceID("100")+`"]`)
	lacks(t, "api", body, append(secrets, "Disque", "Site lent")...)
	if code != 200 {
		t.Errorf("api: %d", code)
	}
	_, body = b.api(raw, "/notifications")
	contains(t, "api notifications", body, serviceID("100"))
	backups, _ := b.token(alice, tenant.SecBackups)
	if code, _ := b.api(backups, "/incidents"); code != 403 {
		t.Errorf("a token without the services: %d", code)
	}
	_, body = b.api(backups, "/notifications")
	lacks(t, "a token without the services", body, serviceID("100"))

	b.later(time.Hour)
	now := b.now()
	b.must(b.st.ChangeNotice(ctx, "n1", status.NoticeChange{Update: status.Update{At: now, Stage: status.Resolved, Body: "Réparé."}, ClosedAt: &now}))
	_, body, _ = alice.get("/services/" + serviceID("100"))
	lacks(t, "over", body, "Réparé.")
	_, body, _ = alice.get("/incidents")
	contains(t, "over", body, "Réparé.", "Résolu")
	// The service was made after it: it was never concerned.
	inv.Services[0].CreatedAt, inv.CollectedAt = now.Add(time.Minute), now
	b.must(b.st.SaveInventory(ctx, inv))
	b.later(indexTTL)
	_, body, _ = alice.get("/incidents")
	lacks(t, "made since", body, "Panne réseau")
	inv.Services[0].CreatedAt, inv.CollectedAt = time.Time{}, now.Add(time.Second)
	b.must(b.st.SaveInventory(ctx, inv))
	b.later(incidentKeep + time.Hour)
	_, body, _ = b.as("alice").get("/incidents")
	lacks(t, "old", body, "Panne réseau")
}
