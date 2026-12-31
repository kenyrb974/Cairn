package portal

import (
	"context"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// A VPS shows its state and may be restarted; neither its name nor its
// number on the hypervisor is ever told.
func TestVPS(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	b.allowRestart(true)
	vm := core.VM{Ref: ref("proxmox", "4242"), Name: "secret-vm", Kind: "qemu", NodeName: "secret-host", Status: "running", Restart: true}
	save := func() {
		inv := inventory(b.now())
		inv.VMs = []core.VM{vm}
		inv.Services[1].Status = core.StatusActive
		inv.Services[1].IPs = []netip.Addr{netip.MustParseAddr("8.8.4.9")}
		target := vm.Ref
		inv.Backups = append(inv.Backups, core.Backup{Ref: ref("proxmox-backups", "x"), Name: "vzdump-qemu-4242.vma", CreatedAt: b.now(), Size: 5 << 30, Status: core.BackupOK, Target: &target})
		inv.VMLinks = core.LinkVMs(inv, core.Mapping{inv.Services[1].Ref.String(): vm.Ref.String()})
		b.must(b.st.SaveInventory(ctx, inv))
		b.later(time.Minute)
	}
	save()
	alice, bob := b.as("alice"), b.as("bob")
	page := "/services/" + serviceID("101")
	for _, path := range []string{page, "/sauvegardes", "/"} {
		code, body, _ := alice.get(path)
		if code != 200 {
			t.Fatalf("%s: %d", path, code)
		}
		for _, s := range []string{"secret", "4242"} {
			if strings.Contains(body, s) {
				t.Errorf("%s tells %q", path, s)
			}
		}
	}
	_, body, _ := alice.get(page)
	if !strings.Contains(body, "En marche") || !strings.Contains(body, "8.8.4.9") || !strings.Contains(body, page+"/redemarrer") {
		t.Error("state, address or restart missing")
	}
	if _, body, _ = alice.get("/sauvegardes"); !strings.Contains(body, "Toute la machine") {
		t.Error("backup of the VPS missing")
	}
	if code, _, _ := bob.get(page); code != 404 {
		t.Errorf("another customer: %d", code)
	}
	vm.Restart, vm.Status = false, "stopped"
	save()
	if _, body, _ = alice.get(page); !strings.Contains(body, "Arrêté") || strings.Contains(body, page+"/redemarrer") {
		t.Error("restart offered without the right")
	}
	alice.post(page+"/redemarrer", url.Values{"confirmation": {"oui"}})
	if e, err := b.st.TakeEntry(ctx, true, b.now()); err == nil {
		t.Errorf("asked without the right: %+v", e)
	}
}
