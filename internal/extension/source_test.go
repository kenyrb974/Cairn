package extension

import (
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

func TestCollectedIsChecked(t *testing.T) {
	srv := func(s ...protocol.CollectedServer) *protocol.Collected {
		return &protocol.Collected{Servers: s, Nodes: []protocol.CollectedNode{{ID: "n1", Name: "host"}}}
	}
	p, err := collected("com.example.x", []string{PermProvide}, srv(protocol.CollectedServer{ID: "a/1", Name: "one", NodeID: "n1", IPs: []string{"::ffff:203.0.113.9", "203.0.113.9"}}), time.Now())
	if err != nil || len(p.Servers) != 1 || len(p.Servers[0].IPs) != 1 || p.Servers[0].IPs[0].String() != "203.0.113.9" ||
		p.Servers[0].Ref != (core.SourceRef{System: "extension", Instance: "com.example.x", ID: "a/1"}) {
		t.Fatalf("%+v, %v", p, err)
	}
	for name, c := range map[string]*protocol.Collected{
		"twice":        srv(protocol.CollectedServer{ID: "1", Name: "a"}, protocol.CollectedServer{ID: "1", Name: "b"}),
		"no name":      srv(protocol.CollectedServer{ID: "1", Name: " "}),
		"bad id":       srv(protocol.CollectedServer{ID: "1:2", Name: "a"}),
		"unknown node": srv(protocol.CollectedServer{ID: "1", Name: "a", NodeID: "n2"}),
		"bad address":  srv(protocol.CollectedServer{ID: "1", Name: "a", IPs: []string{"host"}}),
		"zone":         srv(protocol.CollectedServer{ID: "1", Name: "a", IPs: []string{"fe80::1%eth0"}}),
		"too many":     srv(make([]protocol.CollectedServer, maxCollected+1)...),
		"node status":  {Nodes: []protocol.CollectedNode{{ID: "1", Name: "a", Status: "maybe"}}},
	} {
		if _, err := collected("com.example.x", []string{PermProvide}, c, time.Now()); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestBackupsAndDomainsAreChecked(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	all := []string{PermProvide, PermBackups, PermDomains}
	backup := func(f func(*protocol.CollectedBackup)) *protocol.Collected {
		b := protocol.CollectedBackup{ID: "b1", Name: "daily", Status: "ok", CreatedAt: now.Add(-time.Hour)}
		f(&b)
		return &protocol.Collected{Servers: []protocol.CollectedServer{{ID: "1", Name: "a"}}, Backups: []protocol.CollectedBackup{b}}
	}
	record := func(r protocol.CollectedRecord) *protocol.Collected {
		return &protocol.Collected{Zones: []protocol.CollectedZone{{Name: "example.net", Records: []protocol.CollectedRecord{r}}}}
	}
	const uuid = "0d9f1a52-1111-4222-8333-123456789abc"
	for name, x := range map[string]struct {
		f    func(*protocol.CollectedBackup)
		want core.BackupHint
	}{
		"own server": {func(b *protocol.CollectedBackup) { b.ServerID = "1" }, core.BackupHint{Kind: core.HintRef, ID: "extension:com.example.x:1"}},
		"other":      {func(b *protocol.CollectedBackup) { b.Server = "pterodactyl:p:7" }, core.BackupHint{Kind: core.HintRef, ID: "pterodactyl:p:7"}},
		"vm":         {func(b *protocol.CollectedBackup) { b.VMID = "100" }, core.BackupHint{Kind: core.HintVMID, ID: "100"}},
		"by name":    {func(b *protocol.CollectedBackup) { b.Name = uuid + "/x.tar.gz" }, core.BackupHint{Kind: core.HintServerUUID, ID: uuid}},
		"unknown":    {func(*protocol.CollectedBackup) {}, core.BackupHint{}},
	} {
		p, err := collected("com.example.x", all, backup(x.f), now)
		if err != nil || len(p.Backups) != 1 || p.Backups[0].Hint != x.want || p.Backups[0].Ref.Instance != "com.example.x/backups" {
			t.Errorf("%s: %+v, %v", name, p, err)
		}
	}
	p, err := collected("com.example.x", all, record(protocol.CollectedRecord{ID: "1", Type: "SRV", Name: "_minecraft._tcp.Play.example.net.", Value: "host.example.org", Port: 25565}), now)
	if err != nil || len(p.Zones) != 1 || len(p.Records) != 1 || p.Records[0].Name != "_minecraft._tcp.play.example.net" || p.Records[0].Port != 25565 {
		t.Errorf("%+v, %v", p, err)
	}
	zone := protocol.CollectedZone{Name: "example.net"}
	for name, c := range map[string]*protocol.Collected{
		"future":        backup(func(b *protocol.CollectedBackup) { b.CreatedAt = now.Add(48 * time.Hour) }),
		"no date":       backup(func(b *protocol.CollectedBackup) { b.CreatedAt = time.Time{} }),
		"status":        backup(func(b *protocol.CollectedBackup) { b.Status = "" }),
		"verified":      backup(func(b *protocol.CollectedBackup) { b.Verified = "yes" }),
		"size":          backup(func(b *protocol.CollectedBackup) { b.Size = -1 }),
		"no server":     backup(func(b *protocol.CollectedBackup) { b.ServerID = "2" }),
		"two targets":   backup(func(b *protocol.CollectedBackup) { b.ServerID, b.VMID = "1", "100" }),
		"max age":       {BackupMaxAgeHours: -1},
		"zone twice":    {Zones: []protocol.CollectedZone{zone, {Name: "EXAMPLE.net."}}},
		"no dot":        {Zones: []protocol.CollectedZone{{Name: "localhost"}}},
		"outside":       record(protocol.CollectedRecord{ID: "1", Type: "A", Name: "www.badexample.net", Value: "203.0.113.9"}),
		"bad name":      record(protocol.CollectedRecord{ID: "1", Type: "A", Name: "a b.example.net", Value: "203.0.113.9"}),
		"wrong family":  record(protocol.CollectedRecord{ID: "1", Type: "AAAA", Name: "example.net", Value: "203.0.113.9"}),
		"type":          record(protocol.CollectedRecord{ID: "1", Type: "TXT", Name: "example.net", Value: "x"}),
		"SRV, no port":  record(protocol.CollectedRecord{ID: "1", Type: "SRV", Name: "example.net", Value: "a.example.net"}),
		"bad record id": record(protocol.CollectedRecord{Type: "A", Name: "example.net", Value: "203.0.113.9"}),
	} {
		if _, err := collected("com.example.x", all, c, now); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for perm, c := range map[string]*protocol.Collected{
		PermBackups: {Backups: []protocol.CollectedBackup{{ID: "1", Name: "a", Status: "ok", CreatedAt: now}}},
		PermDomains: {Zones: []protocol.CollectedZone{zone}},
	} {
		if _, err := collected("com.example.x", []string{PermProvide}, c, now); err == nil || !strings.Contains(err.Error(), perm) {
			t.Errorf("without %s: %v", perm, err)
		}
	}
}

func TestExtensionBringsBackupsAndDomains(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("collect-more", perms(PermBackups, PermDomains))
	list := Sources(t.Context(), b.st)
	inv := core.Collect(t.Context(), list, nil, time.Now)
	if len(list) != 2 || len(inv.Errors) != 0 || len(inv.Backups) != 1 || len(inv.Zones) != 1 || len(inv.IPs) != 1 {
		t.Fatalf("%d sources, %+v", len(list), inv)
	}
	if s := inv.Sources[0]; s.Name != probeID+"/backups" || s.Kind != core.KindBackup || s.MaxAge != 200*time.Hour {
		t.Errorf("%+v", s)
	}
}

func TestSourceTooOld(t *testing.T) {
	st := newStoreWith(t, time.Now().Add(-time.Hour))
	s := &source{id: probeID, part: parts[0], st: st}
	if _, err := s.Collect(t.Context()); err == nil || !strings.Contains(err.Error(), "depuis le") {
		t.Errorf("old: %v", err)
	}
	if _, err := (&source{id: "com.example.none", part: parts[0], st: st}).Collect(t.Context()); err == nil {
		t.Error("nothing sent yet, no error")
	}
}

func newStoreWith(t *testing.T, at time.Time) store.ExtensionStore {
	t.Helper()
	_, st := newAdmin(t)
	if err := st.SetExtensionObjects(t.Context(), store.ExtensionObjects{ID: probeID, At: at, Objects: "{}"}); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestExtensionAsSource(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("", perms(PermProvide))
	list := Sources(t.Context(), b.st)
	if len(list) != 1 {
		t.Fatalf("%d sources", len(list))
	}
	inv := core.Collect(t.Context(), list, nil, time.Now)
	if len(inv.Servers) != 1 || inv.Servers[0].Name != "outside" || len(inv.Nodes) != 1 || !inv.Sources[0].OK {
		t.Fatalf("%+v", inv)
	}
	if err := b.a.Disable(t.Context(), "keny", probeID); err != nil {
		t.Fatal(err)
	}
	if list := Sources(t.Context(), b.st); len(list) != 0 {
		t.Error("still a source once stopped")
	}
}

func TestExtensionSourceFailures(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	for _, mode := range []string{"collect-bad", "collect-fail"} {
		b := newBench(t, fast)
		b.running(mode, perms(PermProvide))
		b.until(mode+" in the log", func() bool {
			lines, _ := ReadLog(b.a.Dir, probeID, 50)
			return strings.Contains(strings.Join(lines, "\n"), "non lue")
		})
		if _, err := b.st.ExtensionObjects(t.Context(), probeID); err == nil {
			t.Errorf("%s: stored", mode)
		}
	}
	// Without the permission, nothing is asked.
	b := newBench(t, fast)
	b.running("", perms(PermInfra))
	time.Sleep(200 * time.Millisecond)
	if _, err := b.st.ExtensionObjects(t.Context(), probeID); err == nil || len(Sources(t.Context(), b.st)) != 0 {
		t.Error("read without the permission")
	}
}
