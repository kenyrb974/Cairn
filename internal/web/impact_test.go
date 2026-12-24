package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestNodeImpact(t *testing.T) {
	inv := demoInventory()
	ix := newIndex(inv)
	eu1 := ix.impact(ix.nodes["pterodactyl:eu:1"])
	// bob-modded is suspended, but bob also has bob-creative running there.
	if eu1.Emails != "alice@example.net, bob@example.net" || len(eu1.Rows) != 3 || !eu1.Rows[2].Suspended {
		t.Errorf("eu1: emails %q, %d rows", eu1.Emails, len(eu1.Rows))
	}
	// The host carries the VMs eu1 and eu2: everybody.
	host := ix.impact(ix.nodes["proxmox:pve:pve1"])
	if !host.Host || len(host.Nodes) != 2 || len(host.Rows) != 5 || host.Emails != "admin@example.net, alice@example.net, bob@example.net, chloe@example.net" {
		t.Errorf("pve1: %d nodes, %d rows, emails %q", len(host.Nodes), len(host.Rows), host.Emails)
	}

	// A customer whose only server is suspended is not called about it.
	inv.Servers[4].Suspended = true
	if got := newIndex(inv).impact(inv.Nodes[0]).Emails; got != "alice@example.net" {
		t.Errorf("suspended only: %q", got)
	}
	// Two VMs with the node's name: no guess.
	inv.VMs[2].Name = "EU1"
	if d := newIndex(inv).impact(inv.Nodes[2]); len(d.Nodes) != 1 || d.Nodes[0].Name != "eu2" {
		t.Errorf("ambiguous VM name: %+v", d.Nodes)
	}
}

func TestNodeImpactCSV(t *testing.T) {
	s, st := demoServer(t)
	inv := demoInventory()
	inv.Servers[0].Name = "=1+1"
	if err := st.SaveInventory(t.Context(), inv); err != nil {
		t.Fatal(err)
	}
	h := handler(t, s)
	res, body := get(t, h, "/infra/nodes/"+url.PathEscape("pterodactyl:eu:1")+"/clients.csv")
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("csv: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	if strings.Count(body, "\n") != 4 || !strings.Contains(body, "Alice Martin;alice@example.net;'=1+1;203.0.113.10;eu1;survie-alice;active;non") {
		t.Errorf("csv:\n%s", body)
	}
	if res, _ := get(t, h, "/infra/nodes/"+url.PathEscape("pterodactyl:eu:99")); res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown node: %d", res.StatusCode)
	}
}
