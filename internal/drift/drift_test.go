package drift

import (
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

func ref(sys, id string) core.SourceRef { return core.SourceRef{System: sys, Instance: "x", ID: id} }

func inventory(billingOK, panelOK bool) *core.Inventory {
	svc := func(id string, st core.ServiceStatus, hint string) core.Service {
		return core.Service{Ref: ref("clientxcms", id), Name: "s" + id, Status: st, PanelType: "pterodactyl", ServerHint: hint}
	}
	srv := func(id, ext string, susp bool) core.Server {
		return core.Server{Ref: ref("pterodactyl", id), Name: "v" + id, ExternalID: ext, Suspended: susp}
	}
	services := []core.Service{
		svc("1", core.StatusActive, ""),   // D01 with server 10 suspended
		svc("2", core.StatusExpired, ""),  // D02 with server 20 running
		svc("3", core.StatusActive, ""),   // ok with 30
		svc("4", core.StatusActive, ""),   // D04: no server
		svc("5", core.StatusActive, "99"), // D09: hint 99, external_id says 50
		svc("6", core.StatusPending, ""),  // pending without server: not D04
	}
	services[2].IPs = []netip.Addr{netip.MustParseAddr("203.0.113.9")} // D05
	servers := []core.Server{
		srv("10", "1", true), srv("20", "2", false), srv("30", "3", false),
		srv("40", "", false), // D03 orphan
		srv("50", "5", false),
	}
	inv := &core.Inventory{
		Sources: []core.SourceInfo{
			{Name: "main", System: "clientxcms", Kind: core.KindBilling, OK: billingOK},
			{Name: "eu", System: "pterodactyl", Kind: core.KindPanel, OK: panelOK},
		},
	}
	if billingOK {
		inv.Services = services
	}
	if panelOK {
		inv.Servers = servers
	}
	inv.Links = core.LinkServices(inv.Services, inv.Servers, nil)
	return inv
}

func codes(r *Report) map[string]int {
	m := map[string]int{}
	for _, f := range r.Findings {
		m[f.Code]++
	}
	return m
}

func TestAnalyze(t *testing.T) {
	r := Analyze(inventory(true, true))
	got := codes(r)
	want := map[string]int{"D01": 1, "D02": 1, "D03": 1, "D04": 1, "D05": 1, "D09": 1}
	for c, n := range want {
		if got[c] != n {
			t.Errorf("%s = %d, want %d (all: %v)", c, got[c], n, got)
		}
	}
	if len(got) != len(want) {
		t.Errorf("unexpected findings: %v", got)
	}
	if !r.HasHigh() || r.Findings[0].Severity != High {
		t.Error("high findings must come first")
	}
	if len(r.NotEvaluated) != 0 {
		t.Errorf("not evaluated = %v", r.NotEvaluated)
	}
}

func TestFailedBillingDoesNotInventOrphans(t *testing.T) {
	r := Analyze(inventory(false, true))
	if len(r.Findings) != 0 {
		t.Fatalf("findings with billing down: %+v", r.Findings)
	}
	skipped := map[string]bool{}
	for _, s := range r.NotEvaluated {
		skipped[s.Code] = true
	}
	for _, c := range []string{"D01", "D02", "D03"} {
		if !skipped[c] {
			t.Errorf("%s should be not evaluated", c)
		}
	}
}

func TestFailedPanelDoesNotInventMissingServers(t *testing.T) {
	r := Analyze(inventory(true, false))
	for _, f := range r.Findings {
		if f.Code == "D04" {
			t.Fatalf("D04 reported with panel down: %+v", f)
		}
	}
}

// An extension that fails must not switch off the rules of the real panels.
func TestFailedExtensionKeepsTheRules(t *testing.T) {
	inv := inventory(true, true)
	inv.Sources = append(inv.Sources, core.SourceInfo{Name: "com.example.x", System: core.SystemExtension, Kind: core.KindPanel})
	if n := Analyze(inv).Counts; n[Medium] != Analyze(inventory(true, true)).Counts[Medium] {
		t.Fatalf("counts changed: %v", n)
	}
}

func TestD07DNSInServerRanges(t *testing.T) {
	ip := netip.MustParseAddr
	inv := &core.Inventory{
		Sources: []core.SourceInfo{
			{Name: "eu", System: "pterodactyl", Kind: core.KindPanel, OK: true},
			{Name: "cf", System: "cloudflare", Kind: core.KindNetwork, OK: true},
		},
		Servers: []core.Server{{Ref: ref("pterodactyl", "5"), IPs: []netip.Addr{ip("203.0.113.10")}}},
		IPs: []core.IPRecord{
			{Ref: ref("cloudflare", "a"), Addr: ip("203.0.113.10"), Label: "play.example.com"}, // used
			{Ref: ref("cloudflare", "b"), Addr: ip("203.0.113.50"), Label: "old.example.com"},  // same /24, unused
			{Ref: ref("cloudflare", "c"), Addr: ip("198.51.100.7"), Label: "www.example.com"},  // other range
		},
	}
	r := Analyze(inv)
	var d07 []Finding
	for _, f := range r.Findings {
		if f.Code == "D07" {
			d07 = append(d07, f)
		}
	}
	if len(d07) != 1 || d07[0].DNS.ID != "b" {
		t.Fatalf("D07 = %+v", d07)
	}

	inv.Sources[0].OK = false
	for _, f := range Analyze(inv).Findings {
		if f.Code == "D07" {
			t.Fatal("D07 must not run when a panel failed")
		}
	}
}

func TestD10PanelNodeOnStoppedVM(t *testing.T) {
	inv := &core.Inventory{
		Sources: []core.SourceInfo{
			{Name: "eu", System: "pterodactyl", Kind: core.KindPanel, OK: true},
			{Name: "pve", System: "proxmox", Kind: core.KindHypervisor, OK: true},
		},
		Nodes: []core.Node{
			{Ref: ref("pterodactyl", "1"), Name: "Europe 1", FQDN: "node-eu-1.example.com"},
			{Ref: ref("pterodactyl", "2"), Name: "node-eu-2", FQDN: "n2.example.com"},
			{Ref: ref("pterodactyl", "3"), Name: "node-us", FQDN: "us.example.com"},
			{Ref: ref("proxmox", "pve1"), Name: "pve1", Status: "online"}, // hypervisor node: ignored
		},
		VMs: []core.VM{
			{Ref: ref("proxmox", "100"), Name: "node-eu-1", Kind: "qemu", Status: "stopped"},
			{Ref: ref("proxmox", "101"), Name: "NODE-EU-2", Kind: "lxc", Status: "running"},
			{Ref: ref("proxmox", "9000"), Name: "node-us", Kind: "qemu", Status: "stopped", Template: true},
		},
	}
	var d10 []Finding
	for _, f := range Analyze(inv).Findings {
		if f.Code == "D10" {
			d10 = append(d10, f)
		}
	}
	if len(d10) != 1 || d10[0].Node.ID != "1" || d10[0].Server.ID != "100" {
		t.Fatalf("D10 = %+v", d10)
	}
}

func TestDisks(t *testing.T) {
	worn := func(v int) *int { return &v }
	node := func(name string, h *core.Hardware) core.Node {
		return core.Node{Ref: core.SourceRef{System: "proxmox", Instance: "pve", ID: name}, Name: name, Hardware: h}
	}
	inv := &core.Inventory{Sources: []core.SourceInfo{{Name: "pve", Kind: core.KindHypervisor, OK: true}}, Nodes: []core.Node{
		node("a", &core.Hardware{DisksRead: true, Disks: []core.Disk{
			{Path: "/dev/sda", Health: core.DiskFailing, Serial: "SECRET1", Worn: worn(95)}, {Path: "/dev/sdb", Health: core.DiskFailing},
			{Path: "/dev/sdc", Health: core.DiskOK, Worn: worn(89)}, {Path: "/dev/sdd"}}}),
		{Ref: core.SourceRef{System: "pterodactyl", Instance: "eu", ID: "1"}}}} // a panel says nothing of its disks
	var got []string
	r := Analyze(inv)
	for _, f := range r.Findings {
		got = append(got, f.Code+f.Disk)
		if strings.Contains(f.Message, "SECRET1") {
			t.Error("the serial number is in a message")
		}
	}
	slices.Sort(got)
	if want := []string{"D16/dev/sda", "D16/dev/sdb", "D17/dev/sda"}; !slices.Equal(got, want) {
		t.Errorf("got %v", got)
	}
	skipped := func(r *Report) bool {
		return slices.ContainsFunc(r.NotEvaluated, func(s Skipped) bool { return s.Code == "D16" })
	}
	if skipped(r) {
		t.Error("everything was read")
	}
	inv.Nodes = append(inv.Nodes, node("b", nil))
	if !skipped(Analyze(inv)) {
		t.Error("b was not read")
	}
}

// A server somebody keeps on purpose is no orphan, until its last day.
func TestOwnServers(t *testing.T) {
	day := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	for _, x := range []struct {
		own  *core.OwnUse
		at   time.Time
		want int
	}{
		{nil, day, 1},
		{&core.OwnUse{Use: core.UseInternal}, day, 0},
		{&core.OwnUse{Use: core.UseTest, Until: day}, day.Add(23 * time.Hour), 0},
		{&core.OwnUse{Use: core.UseTest, Until: day}, day.Add(24 * time.Hour), 1},
	} {
		inv := inventory(true, true)
		inv.CollectedAt, inv.Servers[3].Own = x.at, x.own
		if n := codes(Analyze(inv))["D03"]; n != x.want {
			t.Errorf("%+v on %s: %d", x.own, x.at, n)
		}
	}
}
