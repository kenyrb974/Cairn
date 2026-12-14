package web

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// demoNow is a fixed clock: the pages show "December 2026" in tests.
var demoNow = time.Date(2026, 12, 13, 18, 30, 0, 0, time.UTC)

func ref(system, instance, id string) core.SourceRef {
	return core.SourceRef{System: system, Instance: instance, ID: id}
}

func ips(s ...string) []netip.Addr {
	out := make([]netip.Addr, len(s))
	for i, v := range s {
		out[i] = netip.MustParseAddr(v)
	}
	return out
}

// demoInventory is a small hoster: ClientXCMS + Pterodactyl + Proxmox +
// Cloudflare, with a few drifts on purpose.
func demoInventory() *core.Inventory {
	cx := func(id string) core.SourceRef { return ref("clientxcms", "main", id) }
	pt := func(id string) core.SourceRef { return ref("pterodactyl", "eu", id) }
	due := demoNow.AddDate(0, 0, 20)
	inv := &core.Inventory{
		CollectedAt: demoNow.Add(-12 * time.Minute),
		Sources: []core.SourceInfo{
			{Name: "main", System: "clientxcms", Kind: core.KindBilling, OK: true},
			{Name: "eu", System: "pterodactyl", Kind: core.KindPanel, OK: true},
			{Name: "pve", System: "proxmox", Kind: core.KindHypervisor, OK: true},
			{Name: "cf", System: "cloudflare", Kind: core.KindNetwork, OK: true},
		},
		Customers: []core.Customer{
			{Ref: cx("1"), Email: "alice@example.net", Name: "Alice Martin"},
			{Ref: cx("2"), Email: "bob@example.net", Name: "Bob Leroy"},
			{Ref: cx("3"), Email: "chloe@example.net", Name: "Chloé Dubois"},
			{Ref: cx("4"), Email: "david@example.net", Name: "David Petit"},
			{Ref: cx("5"), Email: "xss@example.net", Name: "<script>alert(1)</script>"},
		},
		Services: []core.Service{
			{Ref: cx("101"), CustomerEmail: "alice@example.net", Product: "Minecraft 4 Go", Name: "survie-alice", Status: core.StatusActive, DueDate: due, PanelType: "pterodactyl", ServerHint: "11", IPs: ips("203.0.113.10")},
			{Ref: cx("102"), CustomerEmail: "bob@example.net", Product: "Minecraft 8 Go", Name: "bob-modded", Status: core.StatusActive, DueDate: due, PanelType: "pterodactyl", ServerHint: "12"},
			{Ref: cx("103"), CustomerEmail: "chloe@example.net", Product: "Minecraft 4 Go", Name: "chloe-smp", Status: core.StatusSuspended, DueDate: demoNow.AddDate(0, 0, -5), PanelType: "pterodactyl", ServerHint: "13"},
			{Ref: cx("104"), CustomerEmail: "david@example.net", Product: "Rust 6 Go", Name: "david-rust", Status: core.StatusActive, DueDate: due, PanelType: "pterodactyl"},
			{Ref: cx("105"), CustomerEmail: "alice@example.net", Product: "Web Starter", Name: "alice.example.net", Status: core.StatusCancelled, DueDate: demoNow.AddDate(0, -2, 0)},
			{Ref: cx("106"), CustomerEmail: "bob@example.net", Product: "Minecraft 4 Go", Name: "bob-creative", Status: core.StatusActive, DueDate: due, PanelType: "pterodactyl"},
		},
		Servers: []core.Server{
			{Ref: pt("11"), Name: "survie-alice", ExternalID: "101", OwnerEmail: "alice@example.net", NodeID: "1", IPs: ips("203.0.113.10")},
			{Ref: pt("12"), Name: "bob-modded", ExternalID: "102", OwnerEmail: "bob@example.net", NodeID: "1", Suspended: true},
			{Ref: pt("13"), Name: "chloe-smp", ExternalID: "103", OwnerEmail: "chloe@example.net", NodeID: "2"},
			{Ref: pt("14"), Name: "test-staff", OwnerEmail: "admin@example.net", NodeID: "2"},
			{Ref: pt("15"), Name: "bob-creative", OwnerEmail: "bob@example.net", NodeID: "1"},
		},
		Nodes: []core.Node{
			{Ref: pt("1"), Name: "eu1", FQDN: "eu1.nodes.example.net", AllocationsTotal: 40, AllocationsUsed: 37},
			{Ref: pt("2"), Name: "eu2", FQDN: "eu2.nodes.example.net", AllocationsTotal: 60, AllocationsUsed: 21},
			{Ref: ref("proxmox", "pve", "pve1"), Name: "pve1", Status: "online"},
		},
		VMs: []core.VM{
			{Ref: ref("proxmox", "pve", "100"), Name: "eu1", Kind: "qemu", NodeName: "pve1", Status: "running"},
			{Ref: ref("proxmox", "pve", "101"), Name: "eu2", Kind: "qemu", NodeName: "pve1", Status: "running"},
			{Ref: ref("proxmox", "pve", "200"), Name: "backup", Kind: "lxc", NodeName: "pve1", Status: "stopped"},
			{Ref: ref("proxmox", "pve", "9000"), Name: "debian-12", Kind: "qemu", NodeName: "pve1", Status: "stopped", Template: true},
		},
		Zones:   []core.Zone{{Ref: ref("cloudflare", "cf", "z1"), Name: "example.net", Status: "active"}},
		Tunnels: []core.Tunnel{{Ref: ref("cloudflare", "cf", "t1"), Name: "panel", Status: "healthy"}},
		IPs: []core.IPRecord{
			{Ref: ref("cloudflare", "cf", "r1"), Addr: netip.MustParseAddr("203.0.113.10"), Assigned: true, Label: "play.example.net", Zone: "example.net"},
			{Ref: ref("cloudflare", "cf", "r2"), Addr: netip.MustParseAddr("203.0.113.99"), Assigned: true, Label: "old.example.net", Zone: "example.net"},
			{Ref: ref("cloudflare", "cf", "r3"), Addr: netip.MustParseAddr("198.51.100.7"), Assigned: true, Label: "www.example.net", Zone: "example.net", Proxied: true},
		},
		Links: []core.Link{
			{Service: cx("101"), Server: pt("11"), Method: core.LinkExternalID},
			{Service: cx("102"), Server: pt("12"), Method: core.LinkExternalID},
			{Service: cx("103"), Server: pt("13"), Method: core.LinkServerHint},
			{Service: cx("106"), Server: pt("15"), Method: core.LinkProbable},
		},
	}
	return inv
}

const demoSettings = `{
  "regime": "micro",
  "activity": "bic_services",
  "creation_date": "2025-03-01",
  "cfe": {"minimum_base": "597", "commune_rate": 25.5},
  "micro_ceiling": "83600",
  "vat_franchise": "37500",
  "variable_cost_pct": 2.5,
  "nodes": [
    {"name": "eu1", "inventory": "pterodactyl:eu:1", "panel": "pterodactyl", "rent": "64,99", "other": "5"},
    {"name": "eu2", "inventory": "pterodactyl:eu:2", "panel": "pterodactyl", "rent": "39,99"},
    {"name": "web1", "panel": "plesk", "rent": "29,99", "license": "13,50", "since": "2026-02-01"}
  ],
  "offers": [
    {"name": "Minecraft 4 Go", "price": "8", "node": "eu1", "products": ["clientxcms:main:mc4"]}
  ],
  "recurring": [
    {"name": "Noms de domaine", "category": "domaines", "monthly": "2,50"},
    {"name": "Banque pro", "category": "banque", "monthly": "9"}
  ]
}`

// demoServer returns a Server filled with demo data and its store.
func demoServer(t testing.TB) (*Server, *memory.Store) {
	t.Helper()
	st := memory.New()
	ctx := context.Background()
	if err := st.SaveInventory(ctx, demoInventory()); err != nil {
		t.Fatal(err)
	}
	for i, e := range []store.AuditEvent{
		{Actor: "keny", Action: "suspend", Target: "clientxcms:main:103", Step: store.StepIntent, OpID: "op1"},
		{Actor: "keny", Action: "suspend", Target: "clientxcms:main:103", Step: store.StepDone, OpID: "op1", Detail: "billing suspended, panel server suspended"},
	} {
		e.Time = demoNow.Add(time.Duration(i-48) * time.Hour)
		if err := st.AppendAudit(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	l := &finance.Ledger{Store: st, Now: func() time.Time { return demoNow }, Actor: "test"}
	parties := []string{"Alice Martin", "Bob Leroy", "Chloé Dubois", "David Petit"}
	svc := []string{"clientxcms:main:101", "clientxcms:main:102", "clientxcms:main:103", "clientxcms:main:104"}
	n := 0
	for m := 1; m <= 12; m++ {
		count := 6 + m*2
		for k := 0; k < count; k++ {
			n++
			i := k % len(parties)
			day := 1 + (k*3)%27
			amount := finance.Cents(800 + 400*(k%3))
			e := finance.Entry{Kind: finance.Receipt, Date: finance.Date{Time: time.Date(2026, time.Month(m), day, 0, 0, 0, 0, time.UTC)},
				Amount: amount, Party: parties[i], Method: "card", Reference: "FAC-2026-" + itoa3(n), Source: "clientxcms:main",
				ExternalID: itoa3(n), Node: "eu1", Products: []string{"clientxcms:main:mc4"}, Services: []string{svc[i]}}
			if _, err := l.Append(ctx, e); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := l.Append(ctx, finance.Entry{Kind: finance.Purchase, Date: finance.Date{Time: time.Date(2026, time.Month(m), 5, 0, 0, 0, 0, time.UTC)},
			Amount: 1990, Party: "=HYPERLINK(\"x\")", Method: "card", Reference: "ACH-" + itoa3(m), Category: "logiciels"}); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "finance.json")
	if err := os.WriteFile(path, []byte(demoSettings), 0o600); err != nil {
		t.Fatal(err)
	}
	return &Server{Store: st, SettingsPath: path, Loc: mustLoc(t, "Europe/Paris"), Now: func() time.Time { return demoNow }, Version: "test"}, st
}

func itoa3(n int) string {
	return string([]byte{byte('0' + n/100%10), byte('0' + n/10%10), byte('0' + n%10)})
}

func mustLoc(t testing.TB, name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Skip("no tz database:", err)
	}
	return loc
}
