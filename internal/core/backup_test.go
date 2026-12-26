package core

import (
	"testing"
	"time"
)

func TestGuessHint(t *testing.T) {
	cases := map[string]BackupHint{
		"dump/vzdump-qemu-100-2026_12_14-03_00_02.vma.zst":                                 {Kind: HintVMID, ID: "100", Instance: "l"},
		"vzdump-lxc-2001-2026_12_14-03_00_02.tar.zst":                                      {Kind: HintVMID, ID: "2001", Instance: "l"},
		"7F6C2A4E-3B1D-4C5E-9A8F-0123456789AB/1c9e8a2b-0000-4000-8000-00000000abcd.tar.gz": {Kind: HintServerUUID, ID: "7f6c2a4e-3b1d-4c5e-9a8f-0123456789ab", Instance: "l"},
		"1c9e8a2b-0000-4000-8000-00000000abcd.tar.gz":                                      {}, // a backup uuid alone says nothing
		"sites/www.sql.gz": {},
	}
	for path, want := range cases {
		if got := GuessHint(path, "l"); got != want {
			t.Errorf("%s: got %+v, want %+v", path, got, want)
		}
	}
}

func TestLinkAndCoverage(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	inv := &Inventory{
		CollectedAt: now,
		Sources: []SourceInfo{
			{Name: "pve", System: "proxmox", Kind: KindHypervisor, OK: true},
			{Name: "pve2", System: "proxmox", Kind: KindHypervisor, OK: true},
			{Name: "eu", System: "pterodactyl", Kind: KindPanel, OK: true},
			{Name: "nas", System: "dir", Kind: KindBackup, OK: true, MaxAge: 72 * time.Hour},
		},
		VMs: []VM{
			{Ref: SourceRef{"proxmox", "pve", "100"}, Name: "wings", Kind: "qemu"},
			{Ref: SourceRef{"proxmox", "pve", "101"}, Name: "db", Kind: "lxc"},
			{Ref: SourceRef{"proxmox", "pve", "9000"}, Name: "tpl", Kind: "qemu", Template: true},
			{Ref: SourceRef{"proxmox", "pve2", "100"}, Name: "other", Kind: "qemu"},
		},
		Servers: []Server{{Ref: SourceRef{"pterodactyl", "eu", "11"}, Name: "Survie", UUID: "AAAA"}},
		Backups: []Backup{
			{Ref: SourceRef{"dir", "nas", "a"}, CreatedAt: now.Add(-100 * time.Hour), Status: BackupOK, Hint: BackupHint{Kind: HintVMID, ID: "100", Instance: "pve"}},
			{Ref: SourceRef{"dir", "nas", "b"}, CreatedAt: now.Add(-2 * time.Hour), Status: BackupFailed, Hint: BackupHint{Kind: HintVMID, ID: "100", Instance: "pve"}},
			{Ref: SourceRef{"dir", "nas", "c"}, CreatedAt: now.Add(-1 * time.Hour), Status: BackupOK, Hint: BackupHint{Kind: HintVMID, ID: "100"}}, // ambiguous: pve and pve2
			{Ref: SourceRef{"dir", "nas", "d"}, CreatedAt: now.Add(-1 * time.Hour), Status: BackupOK, Hint: BackupHint{Kind: HintServerUUID, ID: "aaaa"}},
		},
	}
	LinkBackups(inv)
	if inv.Backups[0].Target == nil || inv.Backups[0].Target.Instance != "pve" {
		t.Fatalf("backup a target = %v", inv.Backups[0].Target)
	}
	if inv.Backups[2].Target != nil {
		t.Errorf("ambiguous vmid linked to %v", inv.Backups[2].Target)
	}
	if inv.Backups[3].Target == nil || inv.Backups[3].Target.ID != "11" {
		t.Errorf("uuid link = %v", inv.Backups[3].Target)
	}
	cov := map[string]BackupCoverage{}
	for _, c := range Coverage(inv) {
		cov[c.Target.String()] = c
	}
	if _, ok := cov["proxmox:pve:9000"]; ok {
		t.Error("templates must not be listed")
	}
	vm := cov["proxmox:pve:100"]
	if vm.Count != 2 || vm.Last.Ref.ID != "b" || vm.LastOK.Ref.ID != "a" || !vm.Covered || vm.MaxAge != 72*time.Hour {
		t.Fatalf("vm 100 = %+v", vm)
	}
	if !vm.Stale(now) {
		t.Error("newest good backup is 100h old, max 72h: stale")
	}
	ct := cov["proxmox:pve:101"]
	if !ct.Covered || ct.Kind != "ct" || !ct.Stale(now) {
		t.Errorf("ct 101 = %+v", ct)
	}
	if other := cov["proxmox:pve2:100"]; other.Covered || other.Stale(now) {
		t.Errorf("pve2 has no backups at all, it is not covered: %+v", other)
	}
	if srv := cov["pterodactyl:eu:11"]; !srv.Covered || srv.Stale(now) {
		t.Errorf("server = %+v", srv)
	}
}

// Backups that could not be read are not missing backups.
func TestCoverageOfUnreadBackups(t *testing.T) {
	now := time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC)
	uuid := func(n string) string { return "0000000" + n + "-0000-4000-8000-000000000000" }
	inv := &Inventory{CollectedAt: now, Sources: []SourceInfo{{Name: "sauv", Kind: KindBackup, OK: true}}}
	for _, n := range []string{"1", "2", "3", "4"} {
		inv.Servers = append(inv.Servers, Server{Ref: SourceRef{System: "pterodactyl", Instance: "eu", ID: n}, UUID: uuid(n)})
	}
	for n, age := range map[string]time.Duration{"1": time.Hour, "3": time.Hour} {
		inv.Backups = append(inv.Backups, Backup{Ref: SourceRef{System: "s3", Instance: "sauv", ID: n}, Status: BackupOK,
			CreatedAt: now.Add(-age), Hint: BackupHint{Kind: HintServerUUID, ID: uuid(n)}})
	}
	// 2 and 3 are suspended; a recent backup of 3 is known from elsewhere.
	inv.UnreadBackups = []BackupHint{{Kind: HintServerUUID, ID: uuid("2"), Instance: "eu"}, {Kind: HintServerUUID, ID: uuid("3"), Instance: "eu"}}
	LinkBackups(inv)
	for _, c := range Coverage(inv) {
		if covered, stale := c.Target.ID != "2", c.Target.ID == "4"; c.Covered != covered || c.Stale(now) != stale {
			t.Errorf("server %s: covered %v, stale %v", c.Target.ID, c.Covered, c.Stale(now))
		}
	}
}
