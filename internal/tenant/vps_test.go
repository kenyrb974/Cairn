package tenant

import (
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

func TestVPS(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	r := func(system, id string) core.SourceRef { return core.SourceRef{System: system, Instance: "x", ID: id} }
	vm, ours := r("proxmox", "4242"), r("proxmox", "4343")
	inv := &core.Inventory{
		CollectedAt: now, Sources: []core.SourceInfo{{Name: "x", Kind: core.KindBackup}},
		Customers: []core.Customer{{Ref: r("clientxcms", "1"), Name: "Alice"}},
		Services: []core.Service{{Ref: r("clientxcms", "10"), CustomerID: "1", Name: "Mon VPS", Status: core.StatusActive,
			IPs: []netip.Addr{netip.MustParseAddr("8.8.4.4"), netip.MustParseAddr("10.0.0.7")}}, {Ref: r("clientxcms", "11"), CustomerID: "1", Name: "Autre", Status: core.StatusActive}},
		Nodes: []core.Node{{Ref: r("proxmox", "secret-host"), Name: "secret-host"}},
		VMs:   []core.VM{{Ref: vm, Name: "secret-name", Kind: "qemu", NodeName: "secret-host", Status: "running", Restart: true}, {Ref: ours, Name: "infra", Status: "running", Restart: true}},
	}
	for i, ref := range []core.SourceRef{r("proxmox-backups", "a"), r("s3", "b"), r("proxmox-backups", "c")} {
		target := vm
		if i == 2 {
			target = ours
		}
		inv.Backups = append(inv.Backups, core.Backup{Ref: ref, Name: "vzdump-qemu-4242-secret.tar.gz", CreatedAt: now.Add(-time.Hour), Size: 1, Status: core.BackupOK, Target: &target})
	}
	inv.VMLinks = core.LinkVMs(inv, core.Mapping{"clientxcms:x:10": vm.String()})
	ix := NewIndex(inv, nil, nil)
	b, err := json.Marshal(ix)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"secret", "4242", "10.0.0.7", "infra"} {
		if strings.Contains(string(b), s) {
			t.Errorf("the index holds %q: %s", s, b)
		}
	}
	view, err := ix.View(Access{Customer: "clientxcms:x:1", Rights: OwnerRights()}, now)
	if err != nil {
		t.Fatal(err)
	}
	sv, _ := view.Service(ID("clientxcms:x:10"))
	if sv.Server == nil || sv.Server.Machine != "on" || !slices.Equal(sv.Server.Addresses, []string{"8.8.4.4"}) || !sv.CanAct(ActionRestart) || sv.CanAct(ActionBackup) || sv.CanAct(ActionRestore) {
		t.Fatalf("%+v", sv.Server)
	}
	if !sv.Backups.Known || sv.Backups.LastOK == nil || len(sv.Backups.List) != 2 || sv.Backups.List[0].ID+sv.Backups.List[1].ID+sv.Backups.List[0].Stored+sv.Backups.List[1].Stored != "" {
		t.Errorf("%+v", sv.Backups)
	}
	if got := view.ServerOf(inv, sv.ID); got != vm.String() {
		t.Errorf("server: %q", got)
	}
	if other, _ := view.Service(ID("clientxcms:x:11")); other.Server != nil {
		t.Errorf("a service without a VPS: %+v", other.Server)
	}

	// An incident on its host reaches it.
	if !slices.Contains(sv.places, placeKey(vm.String())) || !slices.Contains(sv.places, placeKey("proxmox:x:secret-host")) {
		t.Errorf("places: %v", sv.places)
	}
	inv.VMs[0].Restart, inv.VMs[0].Status = false, "stopped"
	view, _ = NewIndex(inv, nil, nil).View(Access{Customer: "clientxcms:x:1", Rights: OwnerRights()}, now)
	if sv, _ = view.Service(sv.ID); sv.Server.Machine != "off" || sv.CanAct(ActionRestart) {
		t.Errorf("%+v", sv.Server)
	}
}
