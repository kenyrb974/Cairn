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

func worn(v int) *int { return &v }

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

func endpoints(s ...string) []netip.AddrPort {
	out := make([]netip.AddrPort, len(s))
	for i, v := range s {
		out[i] = netip.MustParseAddrPort(v)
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
			{Name: "pbs", System: "pbs", Kind: core.KindBackup, OK: true},
			{Name: "wings", System: "pterodactyl-backups", Kind: core.KindBackup, OK: true},
			{Name: "drive", System: "gdrive", Kind: core.KindBackup, OK: true, MaxAge: 8 * 24 * time.Hour},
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
			{Ref: pt("11"), UUID: "1a7ce997-259b-452e-8b4e-cecc464142ca", Size: &core.Size{Memory: 4 << 10, Disk: 20 << 10, Ports: 2}, Name: "survie-alice", ExternalID: "101", OwnerEmail: "alice@example.net", NodeID: "1", IPs: ips("203.0.113.10"), Endpoints: endpoints("203.0.113.10:25565", "203.0.113.10:8123")},
			{Ref: pt("12"), UUID: "5d2f4e1b-8c3a-4b2d-9e1f-0a1b2c3d4e5f", Size: &core.Size{Memory: 8 << 10, Disk: 40 << 10, Ports: 1}, Name: "bob-modded", ExternalID: "102", OwnerEmail: "bob@example.net", NodeID: "1", Suspended: true, Endpoints: endpoints("10.0.0.1:25570")},
			{Ref: pt("13"), UUID: "9e8d7c6b-5a4f-4e3d-8c2b-1a0f9e8d7c6b", Size: &core.Size{Memory: 4 << 10, Disk: 30 << 10, Ports: 1}, Name: "chloe-smp", ExternalID: "103", OwnerEmail: "chloe@example.net", NodeID: "2", Endpoints: endpoints("10.0.0.2:8100")},
			{Ref: pt("14"), UUID: "0f1e2d3c-4b5a-4968-8776-655443322110", Size: &core.Size{Memory: 0 << 10, Disk: 0 << 10, Ports: 1}, Name: "test-staff", OwnerEmail: "admin@example.net", NodeID: "2"},
			{Ref: pt("15"), UUID: "c0ffee00-1234-4abc-8def-0123456789ab", Size: &core.Size{Memory: 4 << 10, Disk: 20 << 10, Ports: 1}, Name: "bob-creative", OwnerEmail: "bob@example.net", NodeID: "1"},
		},
		Nodes: []core.Node{
			{Ref: pt("1"), Name: "eu1", FQDN: "eu1.nodes.example.net", AllocationsTotal: 40, AllocationsUsed: 37,
				Resources: &core.Resources{MemoryTotal: 64 << 10, MemoryLimit: 64 << 10, MemorySold: 58 << 10, DiskTotal: 900 << 10, DiskLimit: 900 << 10, DiskSold: 610 << 10}},
			{Ref: pt("2"), Name: "eu2", FQDN: "eu2.nodes.example.net", AllocationsTotal: 60, AllocationsUsed: 21,
				Resources: &core.Resources{MemoryTotal: 128 << 10, MemoryLimit: 128 << 10, MemorySold: 76 << 10, DiskTotal: 1800 << 10, DiskLimit: 1800 << 10, DiskSold: 420 << 10, Unlimited: 1}},
			{Ref: ref("proxmox", "pve", "pve1"), Name: "pve1", Status: "online", Hardware: &core.Hardware{CPU: "AMD EPYC 7302P 16-Core Processor", Sockets: 1, Threads: 32, Memory: 128 << 30, System: "Proxmox VE 8.4.1", DisksRead: true, Disks: []core.Disk{
				{Path: "/dev/nvme0n1", Model: "SAMSUNG MZQL2960HCJR", Serial: "S64FNE0R000001", Type: "nvme", Size: 960197124096, Health: core.DiskOK, Worn: worn(12)},
				{Path: "/dev/nvme1n1", Model: "SAMSUNG MZQL2960HCJR", Serial: "S64FNE0R000002", Type: "nvme", Size: 960197124096, Health: core.DiskOK, Worn: worn(91)},
				{Path: "/dev/sda", Model: "ST8000NM000A", Serial: "WKD00001", Type: "hdd", Size: 8001563222016, Health: core.DiskFailing}}}},
		},
		VMs: []core.VM{
			{Ref: ref("proxmox", "pve", "100"), Name: "eu1", Kind: "qemu", NodeName: "pve1", Status: "running"},
			{Ref: ref("proxmox", "pve", "101"), Name: "eu2", Kind: "qemu", NodeName: "pve1", Status: "running"},
			{Ref: ref("proxmox", "pve", "200"), Name: "backup", Kind: "lxc", NodeName: "pve1", Status: "stopped"},
			{Ref: ref("proxmox", "pve", "9000"), Name: "debian-12", Kind: "qemu", NodeName: "pve1", Status: "stopped", Template: true},
		},
		Zones: []core.Zone{{Ref: ref("cloudflare", "cf", "z1"), Name: "example.net", Status: "active"}},
		Tunnels: []core.Tunnel{
			{Ref: ref("cloudflare", "cf", "t1"), Name: "panel", Status: "healthy", RoutesRead: true, Routes: []core.TunnelRoute{
				{Hostname: "map.example.net", Service: "http://203.0.113.10:8123"},
				{Hostname: "panel.example.net", Service: "http://localhost:80"},
				{Hostname: "chloe.example.net", Service: "http://10.0.0.2:8100"},
				{Hostname: "forgotten.example.net", Service: "http://localhost:9000"},
			}},
			{Ref: ref("cloudflare", "cf", "t2"), Name: "atelier", Status: "down", Local: true},
		},
		Records: []core.DNSRecord{
			{Ref: ref("cloudflare", "cf", "c1"), Type: "CNAME", Name: "map.example.net", Target: "t1.cfargotunnel.com", Zone: "example.net", Proxied: true},
			{Ref: ref("cloudflare", "cf", "c2"), Type: "CNAME", Name: "panel.example.net", Target: "t1.cfargotunnel.com", Zone: "example.net", Proxied: true},
			{Ref: ref("cloudflare", "cf", "c3"), Type: "CNAME", Name: "chloe.example.net", Target: "t1.cfargotunnel.com", Zone: "example.net", Proxied: true},
			{Ref: ref("cloudflare", "cf", "c4"), Type: "CNAME", Name: "david-rust.example.net", Target: "t2.cfargotunnel.com", Zone: "example.net", Proxied: true},
			{Ref: ref("cloudflare", "cf", "c5"), Type: "CNAME", Name: "beta.example.net", Target: "gone.cfargotunnel.com", Zone: "example.net", Proxied: true},
			{Ref: ref("cloudflare", "cf", "c6"), Type: "SRV", Name: "_minecraft._tcp.modded.example.net", Target: "eu1.nodes.example.net", Port: 25570, Zone: "example.net"},
		},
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
	inv.Backups = demoBackups()
	core.LinkBackups(inv)
	return inv
}

// demoInventoryBefore is the same hoster a day earlier: bob-creative was
// not sold yet, bob-modded ran on eu2, chloe-smp was paid, and a server
// has been deleted since.
func demoInventoryBefore() *core.Inventory {
	inv := demoInventory()
	inv.CollectedAt = inv.CollectedAt.Add(-25 * time.Hour)
	inv.Services = inv.Services[:5] // without bob-creative
	inv.Services[2].Status = core.StatusActive
	inv.Servers = inv.Servers[:4]
	inv.Servers[1].NodeID, inv.Servers[1].Suspended = "2", false
	inv.Servers = append(inv.Servers, core.Server{Ref: ref("pterodactyl", "eu", "9"), Name: "ancien-cs2", OwnerEmail: "david@example.net", NodeID: "2"})
	inv.IPs[0].Addr = netip.MustParseAddr("203.0.113.11")
	inv.Links = inv.Links[:3]
	return inv
}

// demoBackups: daily PBS snapshots, Wings backups and a Drive folder
// that stopped receiving files.
func demoBackups() []core.Backup {
	day := time.Date(2026, 12, 13, 3, 0, 0, 0, time.UTC)
	var out []core.Backup
	pbs := func(kind, vmid string, at time.Time, size int64, verified string) {
		name := kind + "/" + vmid + "/" + at.Format(time.RFC3339)
		out = append(out, core.Backup{Ref: ref("pbs", "pbs", "main:"+name), Name: name, Location: "main", Size: size, CreatedAt: at,
			Status: core.BackupOK, Verified: verified, Hint: core.BackupHint{Kind: core.HintVMID, ID: vmid, Instance: "pve"}})
	}
	for d := 0; d < 7; d++ {
		at := day.AddDate(0, 0, -d)
		pbs("vm", "100", at.Add(2*time.Minute), 34<<30, "ok")
		v := "ok"
		if d == 0 {
			v = "failed"
		}
		pbs("vm", "101", at.Add(9*time.Minute), 21<<30, v)
	}
	pbs("ct", "200", day.AddDate(0, 0, -5), 3<<30, "ok")
	wings := func(id, server, name string, at time.Time, size int64, status core.BackupStatus, locked bool) {
		out = append(out, core.Backup{Ref: ref("pterodactyl-backups", "wings", id), Name: name, Location: server, Size: size, CreatedAt: at,
			Status: status, Protected: locked, Hint: core.BackupHint{Kind: core.HintServerUUID, ID: map[string]string{
				"survie-alice": "1a7ce997-259b-452e-8b4e-cecc464142ca", "bob-modded": "5d2f4e1b-8c3a-4b2d-9e1f-0a1b2c3d4e5f",
				"bob-creative": "c0ffee00-1234-4abc-8def-0123456789ab", "chloe-smp": "9e8d7c6b-5a4f-4e3d-8c2b-1a0f9e8d7c6b"}[server]}})
	}
	wings("b1", "survie-alice", "Sauvegarde automatique", day.Add(time.Hour), 512<<20, core.BackupOK, false)
	wings("b2", "survie-alice", "Avant mise à jour 1.21", day.AddDate(0, 0, -2), 498<<20, core.BackupOK, true)
	wings("b3", "bob-modded", "Sauvegarde automatique", day.AddDate(0, 0, -3), 2<<30, core.BackupOK, false)
	wings("b4", "chloe-smp", "Sauvegarde automatique", day.Add(time.Hour), 0, core.BackupFailed, false)
	wings("b5", "chloe-smp", "Sauvegarde automatique", day.AddDate(0, 0, -1).Add(time.Hour), 301<<20, core.BackupOK, false)
	wings("b6", "bob-creative", "Sauvegarde automatique", day.Add(15*time.Hour), 0, core.BackupRunning, false)
	wings("b7", "bob-creative", "Sauvegarde automatique", day.Add(time.Hour), 750<<20, core.BackupOK, false)
	for d := 10; d < 40; d += 7 {
		at := day.AddDate(0, 0, -d).Add(-2 * time.Hour)
		out = append(out, core.Backup{Ref: ref("gdrive", "drive", "f"+at.Format("0102")), Name: "www-" + at.Format("2006-01-02") + ".sql.gz",
			Location: "sites", Size: 5 << 20, CreatedAt: at, Status: core.BackupOK})
	}
	return out
}

const demoSettings = `{
  "regime": "micro",
  "activity": "bic_services",
  "creation_date": "2025-03-01",
  "cfe": {"minimum_base": "597", "commune_rate": 25.5},
  "micro_ceiling": "83600",
  "vat_franchise": "37500",
  "variable_cost_pct": 2.5,
  "acre": {"until": "2027-02-28", "rate": 15.9},
  "pricing": {"margin": 30, "payment_fee": "0,25", "rounding": "49_99"},
  "dues": {"contributions": "quarterly", "since": "2026-07-01", "method": "card", "account": "Shine", "cfe": true},
  "nodes": [
    {"name": "eu1", "inventory": "pterodactyl:eu:1", "panel": "pterodactyl", "rent": "64,99", "other": "5", "capacity_gb": 64},
    {"name": "eu2", "inventory": "pterodactyl:eu:2", "panel": "pterodactyl", "rent": "39,99"},
    {"name": "web1", "panel": "plesk", "rent": "29,99", "license": "13,50", "capacity_gb": 200, "since": "2026-02-01"}
  ],
  "offers": [
    {"name": "Minecraft 4 Go", "price": "8", "node": "eu1", "products": ["clientxcms:main:mc4", "clientxcms:main:Minecraft 4 Go"], "size_gb": 4, "category": "Jeux"},
    {"name": "Minecraft 6 Go", "price": "0", "node": "eu1", "size_gb": 6, "price_mode": "calculated"},
    {"name": "FiveM 8 Go", "price": "9,99", "node": "eu1", "size_gb": 8, "extra_cost": "1", "margin": 40},
    {"name": "Web Starter", "price": "0", "node": "web1", "size_gb": 10, "price_mode": "calculated", "category": "Web"},
    {"name": "Domaine .fr", "price": "1,50"}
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
	for _, inv := range []*core.Inventory{demoInventoryBefore(), demoInventory()} {
		if err := st.SaveInventory(ctx, inv); err != nil {
			t.Fatal(err)
		}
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
