package drift

import (
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

func backupInventory(nasOK bool) *core.Inventory {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	vm := func(id string) core.SourceRef { return core.SourceRef{System: "proxmox", Instance: "pve", ID: id} }
	inv := &core.Inventory{
		CollectedAt: now,
		Sources: []core.SourceInfo{
			{Name: "pve", System: "proxmox", Kind: core.KindHypervisor, OK: true},
			{Name: "pbs", System: "pbs", Kind: core.KindBackup, OK: true},
			{Name: "drive", System: "gdrive", Kind: core.KindBackup, OK: true, MaxAge: 8 * 24 * time.Hour},
			{Name: "nas", System: "dir", Kind: core.KindBackup, OK: nasOK},
		},
		VMs: []core.VM{
			{Ref: vm("100"), Name: "wings", Kind: "qemu", Status: "running"},
			{Ref: vm("101"), Name: "db", Kind: "lxc", Status: "running"},
			{Ref: vm("102"), Name: "web", Kind: "qemu", Status: "running"},
		},
		Backups: []core.Backup{
			{Ref: core.SourceRef{System: "pbs", Instance: "pbs", ID: "1"}, Name: "vm/100/a", CreatedAt: now.Add(-6 * time.Hour), Status: core.BackupOK, Hint: core.BackupHint{Kind: core.HintVMID, ID: "100"}},
			{Ref: core.SourceRef{System: "pbs", Instance: "pbs", ID: "2"}, Name: "ct/101/a", CreatedAt: now.Add(-3 * 24 * time.Hour), Status: core.BackupOK, Hint: core.BackupHint{Kind: core.HintVMID, ID: "101"}},
			{Ref: core.SourceRef{System: "pbs", Instance: "pbs", ID: "3"}, Name: "vm/102/a", CreatedAt: now.Add(-30 * time.Hour), Status: core.BackupOK, Hint: core.BackupHint{Kind: core.HintVMID, ID: "102"}},
			{Ref: core.SourceRef{System: "pbs", Instance: "pbs", ID: "4"}, Name: "vm/102/b", CreatedAt: now.Add(-6 * time.Hour), Status: core.BackupOK, Verified: "failed", Hint: core.BackupHint{Kind: core.HintVMID, ID: "102"}},
			{Ref: core.SourceRef{System: "gdrive", Instance: "drive", ID: "f"}, Name: "site.sql.gz", CreatedAt: now.Add(-10 * 24 * time.Hour), Status: core.BackupOK},
		},
	}
	core.LinkBackups(inv)
	return inv
}

func TestBackupRules(t *testing.T) {
	r := Analyze(backupInventory(true))
	got := map[string][]string{}
	for _, f := range r.Findings {
		got[f.Code] = append(got[f.Code], f.Message)
	}
	if len(got["D11"]) != 1 || !strings.Contains(got["D11"][0], "proxmox:pve:101") || !strings.Contains(got["D11"][0], "3d old (max 2d)") {
		t.Errorf("D11 = %q", got["D11"])
	}
	if len(got["D12"]) != 1 || !strings.Contains(got["D12"][0], "proxmox:pve:102") || !strings.Contains(got["D12"][0], "failed verification") {
		t.Errorf("D12 = %q", got["D12"])
	}
	// drive: 10 days, max 8 days; nas: empty.
	if len(got["D13"]) != 2 || !strings.Contains(strings.Join(got["D13"], "|"), "drive: newest backup is 10d old (max 8d)") ||
		!strings.Contains(strings.Join(got["D13"], "|"), "nas has no good backup") {
		t.Errorf("D13 = %q", got["D13"])
	}
	if !r.HasHigh() {
		t.Error("D12 is high")
	}
}

func TestBackupRulesWhenASourceFailed(t *testing.T) {
	r := Analyze(backupInventory(false))
	skipped := map[string]bool{}
	for _, s := range r.NotEvaluated {
		skipped[s.Code] = true
	}
	if !skipped["D11"] || !skipped["D13"] {
		t.Errorf("not evaluated = %+v", r.NotEvaluated)
	}
	for _, f := range r.Findings {
		if f.Code == "D11" {
			t.Errorf("D11 must not run: %+v", f)
		}
	}
}

func TestNoBackupSourceNoBackupRule(t *testing.T) {
	inv := backupInventory(true)
	inv.Sources = inv.Sources[:1]
	for _, f := range Analyze(inv).Findings {
		if f.Code >= "D11" {
			t.Errorf("unexpected %+v", f)
		}
	}
}
