package core

import "testing"

func TestLinkVMs(t *testing.T) {
	r := func(system, id string) SourceRef { return SourceRef{System: system, Instance: "x", ID: id} }
	inv := &Inventory{
		Services: []Service{{Ref: r("clientxcms", "1")}, {Ref: r("clientxcms", "2")}, {Ref: r("clientxcms", "3")}, {Ref: r("clientxcms", "4")}, {Ref: r("clientxcms", "5")}, {Ref: r("clientxcms", "6"), Name: "vps6"}},
		VMs: []VM{{Ref: r("proxmox", "100"), Name: "vps"}, {Ref: r("proxmox", "101"), Name: "shared"}, {Ref: r("proxmox", "102"), Name: "eu1"},
			{Ref: r("proxmox", "103"), Name: "model", Template: true}, {Ref: r("proxmox", "106"), Name: "vps6"}},
		Nodes: []Node{{Ref: r("proxmox", "vps"), Name: "vps"}, {Ref: r("pterodactyl", "1"), Name: "EU", FQDN: "eu1.example.net"}},
	}
	m := Mapping{}
	for service, vm := range map[string]string{"1": "100", "2": "101", "3": "101", "4": "102", "5": "103"} {
		m[r("clientxcms", service).String()] = r("proxmox", vm).String()
	}
	inv.VMLinks = LinkVMs(inv, m)
	// Not: given twice, the machine of a panel, a template, or by its name alone.
	if len(inv.VMLinks) != 1 || inv.VMLinks[0].Service.ID != "1" || inv.VMLinks[0].Server.ID != "100" || !inv.VMLinks[0].Safe() {
		t.Errorf("%+v", inv.VMLinks)
	}
	if _, ok := inv.VPS("proxmox:x:100"); !ok {
		t.Error("the VPS is not found")
	}
	if _, ok := inv.VPS("proxmox:x:102"); ok {
		t.Error("a machine of the hoster passes for a VPS")
	}
}

// A service typed in the console may be a VPS too, but never takes one from
// a billing system.
func TestTypedVPS(t *testing.T) {
	vm := func(id string) SourceRef { return SourceRef{System: "proxmox", Instance: "x", ID: id} }
	billed := SourceRef{System: "clientxcms", Instance: "main", ID: "1"}
	inv := &Inventory{Services: []Service{{Ref: billed}}, VMs: []VM{{Ref: vm("100")}, {Ref: vm("101")}}}
	inv.VMLinks = LinkVMs(inv, Mapping{billed.String(): vm("100").String()})
	a, b := ManualRef("a"), ManualRef("b")
	m := Manual{Services: []Service{{Ref: a}, {Ref: b}}, VPS: Mapping{a.String(): vm("100").String(), b.String(): vm("101").String()}}
	for range 2 { // applied again on what it gave
		inv = WithManual(inv, m)
		if len(inv.VMLinks) != 2 || inv.VMLinks[0].Service != billed || inv.VMLinks[1].Service != b {
			t.Fatalf("%+v", inv.VMLinks)
		}
	}
	if inv = WithManual(inv, Manual{}); len(inv.VMLinks) != 1 {
		t.Errorf("%+v", inv.VMLinks)
	}
}
