package web

import (
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
)

func TestPlaceUsage(t *testing.T) {
	ref := func(system, id string) core.SourceRef { return core.SourceRef{System: system, Instance: "x", ID: id} }
	inv := &core.Inventory{
		Nodes: []core.Node{
			{Ref: ref("proxmox", "node/pve1"), Name: "pve1"},
			{Ref: ref("pterodactyl", "1"), Name: "Paris", FQDN: "eu1.nodes.example.net"},
			{Ref: ref("pterodactyl", "2"), Name: "Lille", FQDN: "192.0.2.7"},
			{Ref: ref("pterodactyl", "3"), Name: "twin"}, {Ref: ref("pelican", "3"), Name: "twin"},
		},
		VMs: []core.VM{{Ref: ref("proxmox", "qemu/100"), Name: "eu1", Kind: "qemu"}, {Ref: ref("proxmox", "lxc/101"), Name: "web", Kind: "lxc"}, {Ref: ref("proxmox", "qemu/9"), Name: "base", Template: true}},
	}
	for alias, want := range map[string]string{
		"PVE1.lan":              "node/pve1",
		"eu1.nodes.example.net": "qemu/100", // the VM, not the panel node on it
		"192.0.2.7":             "2",
		"192.0.2.70":            "",
		"web":                   "lxc/101",
		"twin":                  "", // two of them
		"base":                  "",
		"localhost":             "",
		"":                      "",
	} {
		got, _, _, ok := machineCalled(inv, []string{alias})
		if got.ID != want || ok != (want != "") {
			t.Errorf("%q: %v", alias, got)
		}
	}
	own := ref("prometheus", "other:9100")
	list := []core.Usage{
		{Ref: ref("prometheus", "a:9100"), Kind: core.UsageNode, Name: "pve1.lan", Aliases: []string{"pve1.lan"}},
		{Ref: ref("prometheus", "a:9100:/data"), Kind: core.UsageStorage, Name: "/data", Host: "pve1.lan"},
		{Ref: ref("prometheus", "b:9100"), Kind: core.UsageNode, Name: "pve1", Aliases: []string{"pve1"}},
		{Ref: own, Kind: core.UsageNode, Name: "other", Aliases: []string{"other"}},
	}
	placeUsage(list, inv)
	if u := list[0]; u.Ref.ID != "node/pve1" || u.Name != "pve1" || !u.Extra {
		t.Errorf("%+v", u)
	}
	if u := list[1]; u.Host != "pve1" || u.Ref.ID != "a:9100:/data" {
		t.Errorf("%+v", u)
	}
	if u := list[2]; u.Extra || u.Ref.ID != "b:9100" {
		t.Errorf("a second machine took the place of the first: %+v", u)
	}
	if u := list[3]; u.Extra || u.Ref != own {
		t.Errorf("%+v", u)
	}
}
