package core

import (
	"context"
	"net/netip"
	"testing"
	"time"
)

type given struct {
	name, system string
	p            Partial
}

func (g given) Name() string                              { return g.name }
func (g given) System() string                            { return g.system }
func (g given) Kind() Kind                                { return KindNetwork }
func (g given) Collect(context.Context) (*Partial, error) { return &g.p, nil }

// An extension adds domains; it does not redirect those an adapter reads.
func TestExtensionDomainsYield(t *testing.T) {
	zone := func(sys, src, name string) Zone {
		return Zone{Ref: SourceRef{System: sys, Instance: src, ID: name}, Name: name}
	}
	a := func(sys, src, id, zone, name string) IPRecord {
		return IPRecord{Ref: SourceRef{System: sys, Instance: src, ID: id}, Addr: netip.MustParseAddr("203.0.113.9"), Zone: zone, Label: name}
	}
	ext := SystemExtension
	inv := Collect(t.Context(), []Collector{
		given{"e1", ext, Partial{
			Zones: []Zone{zone(ext, "e1", "example.com"), zone(ext, "e1", "sub.example.com"), zone(ext, "e1", "example.org")},
			IPs: []IPRecord{a(ext, "e1", "1", "example.com", "new.example.com"), a(ext, "e1", "2", "sub.example.com", "taken.sub.example.com"),
				a(ext, "e1", "3", "sub.example.com", "free.sub.example.com"), a(ext, "e1", "4", "example.org", "example.org")},
		}},
		given{"e2", ext, Partial{Zones: []Zone{zone(ext, "e2", "example.org")}, IPs: []IPRecord{a(ext, "e2", "1", "example.org", "www.example.org")}}},
		given{"cf", "cloudflare", Partial{Zones: []Zone{zone("cloudflare", "cf", "Example.com")},
			IPs: []IPRecord{a("cloudflare", "cf", "1", "example.com", "taken.sub.example.com")}}},
	}, nil, time.Now)
	got := map[string]int{}
	for _, r := range inv.IPs {
		got[r.Ref.Instance+" "+r.Label]++
	}
	if len(got) != 3 || got["e1 free.sub.example.com"] != 1 || got["e1 example.org"] != 1 || got["cf taken.sub.example.com"] != 1 {
		t.Errorf("%v", got)
	}
	if len(inv.Zones) != 3 || len(inv.Warnings) != 2 {
		t.Errorf("%+v, %+v", inv.Zones, inv.Warnings)
	}
}

func TestLinkBackupByReference(t *testing.T) {
	ref := SourceRef{System: "proxmox", Instance: "p", ID: "100"}
	inv := &Inventory{VMs: []VM{{Ref: ref}}, Backups: []Backup{{Hint: BackupHint{Kind: HintRef, ID: ref.String()}}, {Hint: BackupHint{Kind: HintRef, ID: "x:y:z"}}}}
	LinkBackups(inv)
	if inv.Backups[0].Target == nil || *inv.Backups[0].Target != ref || inv.Backups[1].Target != nil {
		t.Errorf("%+v", inv.Backups)
	}
}
