package web

import (
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/drift"
)

func TestFindingLine(t *testing.T) {
	svc, srv, ct, node, gone := ref("clientxcms", "main", "102"), ref("pterodactyl", "eu", "7"), ref("proxmox", "pve", "200"), ref("proxmox", "pve", "pve1"), ref("pterodactyl", "eu", "99")
	inv := &core.Inventory{
		Services: []core.Service{{Ref: svc, Product: "Minecraft 4 Go"}},
		Servers:  []core.Server{{Ref: srv, Name: "alice-smp"}},
		VMs:      []core.VM{{Ref: ct, Kind: "lxc", Name: "wings-2"}},
		Nodes:    []core.Node{{Ref: node, Name: "pve1"}},
	}
	for want, f := range map[string]drift.Finding{
		"Service actif en facturation, serveur suspendu dans le panel : service « Minecraft 4 Go » n° 102, serveur « alice-smp » (D01)": {Code: "D01", Service: &svc, Server: &srv},
		"Service actif en facturation, serveur suspendu dans le panel : serveur 99 (D01)":                                               {Code: "D01", Server: &gone},
		"Node du panel hébergé sur une VM ou un conteneur Proxmox arrêté : conteneur « wings-2 », machine « pve1 » (D10)":               {Code: "D10", Server: &ct, Node: &node},
		"Disque d'un hôte qui s'annonce en panne : machine « pve1 », disque /dev/sda (D16)":                                             {Code: "D16", Node: &node, Disk: "/dev/sda"},
		"Deux serveurs, services ou machines sur la même adresse : serveur « alice-smp », adresse 203.0.113.9 (D14)":                    {Code: "D14", Server: &srv, Address: "203.0.113.9"},
		"D99 something new": {Code: "D99", Message: "something new"},
	} {
		if got := FindingLine(inv, f); got != want {
			t.Errorf("%s: %q", f.Code, got)
		}
	}
	for _, r := range drift.Rules { // no rule is left in English
		if RuleText(r.Code) == "" {
			t.Errorf("%s has no French text", r.Code)
		}
	}
}

func TestAlertWords(t *testing.T) {
	s, _ := demoServer(t)
	for _, c := range [][5]string{
		{"keny", "suspend", "clientxcms:main:102", "keny", "Suspendre un service"},
		{"client:abc", "restart", "x:y:z", "un client", "Redémarrer un serveur"},
		{"api:grafana/12", "finance.sync", "cairn", "Jeton d'API grafana", ""},
		{"cairn", "task.inventory", "tasks", "Cairn", ""},
	} {
		by, what, on := s.AlertWords(t.Context(), c[0], c[1], c[2])
		if by != c[3] || c[4] != "" && what != c[4] || what == c[1] {
			t.Errorf("%v: %q, %q, %q", c, by, what, on)
		}
		if want := map[string]string{"clientxcms:main:102": " » n° 102", "x:y:z": "x:y:z"}[c[2]]; !strings.HasSuffix(on, want) || want == "" && on != "" {
			t.Errorf("%v: on %q", c, on)
		}
	}
}
