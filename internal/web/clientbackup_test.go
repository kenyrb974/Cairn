package web

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// backupPanel restarts servers and keeps their backups.
type backupPanel struct {
	fakePanel
	*movePanel
}

type backupOperator struct {
	fakeOperator
	p backupPanel
}

func (o backupOperator) Adapter(string) (any, bool) { return o.p, true }

func (x *movePlace) SnapshotURL(_ context.Context, id string) (string, error) {
	return "https://node.example.net/download?token=secret-" + id, nil
}

func (x *movePlace) Snapshots(context.Context) (out []core.Snapshot, _ error) {
	x.p.mu.Lock()
	defer x.p.mu.Unlock()
	for id := range x.p.snaps {
		n, _ := strconv.Atoi(id[strings.LastIndex(id, "-")+1:])
		out = append(out, core.Snapshot{ID: id, At: time.Unix(int64(n), 0), Good: true, Locked: x.p.locked[id]})
	}
	return out, nil
}

func (x *movePlace) SetSnapshotLock(_ context.Context, id string, locked bool) error {
	x.p.mu.Lock()
	defer x.p.mu.Unlock()
	if x.p.locked == nil {
		x.p.locked = map[string]bool{}
	}
	x.p.locked[id] = locked
	return nil
}

// TestClientBackups: what a customer asks of the backups of their server.
func TestClientBackups(t *testing.T) {
	s, st, p, _, _, _ := moveServer(t)
	s.RestartWatch, s.RestartSettle = 50*time.Millisecond, time.Millisecond
	f := s.Operator.(moveOperator).f
	s.Operator = backupOperator{fakeOperator{f}, backupPanel{fakePanel{f}, p}}
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Service 101 has server 11, service 102 of another customer server 12.
	inv, _, err := s.loadInventory(ctx)
	must(err)
	inv = new(core.Inventory{CollectedAt: s.Now(), Sources: inv.Sources, Customers: inv.Customers, Services: inv.Services, Servers: inv.Servers, Links: inv.Links})
	saved := func(id, server string) core.SourceRef {
		target := ref("pterodactyl", "eu", server)
		b := core.Backup{Ref: ref("pterodactyl-backups", "bk", id), Name: id, CreatedAt: s.Now().Add(-time.Hour), Status: core.BackupOK, Target: &target}
		inv.Backups = append(inv.Backups, b)
		return b.Ref
	}
	mine, gone, other := saved("mine", "11"), saved("gone", "11"), saved("other", "12")
	must(st.SaveInventory(ctx, inv))
	p.files["11"], p.power["11"] = map[string]string{"world": "now"}, "running"
	p.snaps["mine"], p.snaps["other"] = map[string]string{"world": "before"}, map[string]string{"world": "of someone else"}

	const customer = "clientxcms:main:1"
	allow := tenant.Settings{Open: true, BackupMake: true, BackupRestore: true, BackupDownload: true}
	must(st.SavePortalSettings(ctx, allow))
	must(st.CreateClientAccess(ctx, tenant.Access{ID: "alice", Account: "alice", Customer: customer, Rights: tenant.OwnerRights(), CreatedAt: s.Now()}))
	must(st.CreateClientAccess(ctx, tenant.Access{ID: "reader", Account: "reader", Customer: customer, Rights: tenant.Rights{AllServices: true, Sections: []string{tenant.SecBackups, tenant.SecBackupDownload}}, CreatedAt: s.Now()}))
	n := 0
	ask := func(who, action string, backup core.SourceRef) tenant.Entry {
		t.Helper()
		n++
		e := tenant.Entry{ID: "b" + string(rune('a'+n)), Customer: customer, Form: action, Account: who, Access: who, Service: tenant.ID("clientxcms:main:101"),
			State: tenant.EntryWaiting, CreatedAt: s.Now(), ExpiresAt: s.Now().Add(tenant.EntryTTL)}
		if backup.ID != "" {
			e.Backup = tenant.BackupID(backup)
		}
		must(st.SendEntry(ctx, e))
		must(s.takeClientActions(ctx, st))
		for range 500 {
			if e, _ = st.EntryByID(ctx, e.ID); e.State != tenant.EntryRunning {
				return e
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("still running: %+v", e)
		return e
	}
	files := func() string {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.files["11"]["world"]
	}

	before := maps.Clone(p.snaps)
	for name, e := range map[string]tenant.Entry{
		"without the right to restore": ask("reader", tenant.ActionRestore, mine),
		"without the right to make":    ask("reader", tenant.ActionBackup, core.SourceRef{}),
		"backup of someone else":       ask("alice", tenant.ActionRestore, other),
		"no backup named":              ask("alice", tenant.ActionRestore, core.SourceRef{}),
		"to protect, of another":       ask("alice", tenant.ActionLock, other),
		"without the right to protect": ask("reader", tenant.ActionLock, mine),
		"link of someone else":         ask("alice", tenant.ActionDownload, other),
	} {
		if e.State != tenant.EntryFailed || e.Message != tenant.BackupRefused || e.Link != "" {
			t.Errorf("%s: %+v", name, e)
		}
	}
	if e := ask("alice", tenant.ActionRestore, gone); e.State != tenant.EntryFailed || e.Message != tenant.BackupGone {
		t.Errorf("gone from the panel: %+v", e)
	}
	// Another operation holds the server.
	release, err := s.Keys.Take(ctx, "pterodactyl:eu:11")
	must(err)
	if e := ask("alice", tenant.ActionRestore, mine); e.Message != tenant.BackupRefused {
		t.Errorf("server in use: %+v", e)
	}
	release()
	if files() != "now" || len(p.locked) != 0 || len(f.calls) != 0 || !maps.EqualFunc(before, p.snaps, maps.Equal) {
		t.Fatalf("something was done: %v, %v", p.files, f.calls)
	}

	if e := ask("alice", tenant.ActionBackup, core.SourceRef{}); e.State != tenant.EntryDone || e.Message != tenant.BackupMade || p.n != 1 {
		t.Errorf("made: %+v, %d", e, p.n)
	}
	if e := ask("alice", tenant.ActionBackup, core.SourceRef{}); e.Message != tenant.BackupRefused || p.n != 1 {
		t.Errorf("again at once: %+v, %d", e, p.n)
	}
	e := ask("reader", tenant.ActionDownload, mine)
	if e.State != tenant.EntryDone || e.Message != tenant.BackupLink || !strings.HasSuffix(e.Link, "secret-mine") || e.LinkUntil == nil || e.LinkUntil.Sub(s.Now()) > 5*time.Minute {
		t.Errorf("link: %+v", e)
	}
	if e := ask("alice", tenant.ActionLock, mine); e.State != tenant.EntryDone || e.Message != tenant.BackupLocked || !p.locked["mine"] {
		t.Errorf("protected: %+v", e)
	}
	if e := ask("alice", tenant.ActionUnlock, mine); e.State != tenant.EntryDone || e.Message != tenant.BackupOpen || p.locked["mine"] {
		t.Errorf("not protected any more: %+v", e)
	}
	// It was running: it runs again.
	if e := ask("alice", tenant.ActionRestore, mine); e.State != tenant.EntryDone || e.Message != tenant.RestoreDone || files() != "before" || len(f.calls) != 1 {
		t.Errorf("restored: %+v, %s, %v", e, files(), f.calls)
	}
	steps := map[string]int{}
	list, _ := st.ListAudit(ctx, store.AuditFilter{Target: "pterodactyl:eu:11"})
	for _, ev := range list {
		steps[ev.Action+" "+string(ev.Step)]++
		if strings.Contains(ev.Detail, "secret") || !strings.HasPrefix(ev.Actor, "client:") {
			t.Errorf("audit: %+v", ev)
		}
	}
	want := map[string]int{"backup.create intent": 1, "backup.create done": 1, "backup.download intent": 1, "backup.download done": 1,
		"backup.lock intent": 1, "backup.lock done": 1, "backup.unlock intent": 1, "backup.unlock done": 1,
		"backup.restore intent": 1, "backup.restore done": 1, "restart intent": 1, "restart done": 1}
	if !maps.Equal(steps, want) {
		t.Errorf("audit: %v", steps)
	}
	jobs, _ := st.Jobs(ctx, 100)
	for _, j := range jobs {
		for _, x := range j.Steps {
			if strings.Contains(x.Note, "secret") {
				t.Errorf("the link is in an operation: %+v", j)
			}
		}
	}
}

// TestClientExport: the owner has their whole server in one archive, and
// downloads it from the export itself.
func TestClientExport(t *testing.T) {
	s, st, p, _, _, _ := moveServer(t)
	f := s.Operator.(moveOperator).f
	s.Operator = backupOperator{fakeOperator{f}, backupPanel{fakePanel{f}, p}}
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	p.files["11"], p.power["11"] = map[string]string{"world": "now"}, "running"
	p.data = &databasePanel{broken: map[string]error{}, list: map[string][]core.Database{"11": {{ID: "a", Name: "s1_shop", Password: "x"}}}}
	p.dbs, s.Copier = 1, p.data
	const customer, server = "clientxcms:main:1", "pterodactyl:eu:11"
	set := tenant.Settings{Open: true, BackupDownload: true}
	must(st.SavePortalSettings(ctx, set))
	must(st.CreateClientAccess(ctx, tenant.Access{ID: "alice", Account: "alice", Customer: customer, Rights: tenant.OwnerRights(), CreatedAt: s.Now()}))
	must(st.CreateClientAccess(ctx, tenant.Access{ID: "helper", Account: "helper", Customer: customer, Rights: tenant.Rights{AllServices: true, Sections: tenant.Sections}, CreatedAt: s.Now()}))
	n := 0
	ask := func(who, action, backup string) tenant.Entry {
		t.Helper()
		n++
		e := tenant.Entry{ID: fmt.Sprintf("export-%d", n), Customer: customer, Form: action, Account: who, Access: who, Service: tenant.ID("clientxcms:main:101"), Backup: backup,
			State: tenant.EntryWaiting, CreatedAt: s.Now(), ExpiresAt: s.Now().Add(tenant.EntryTTL)}
		must(st.SendEntry(ctx, e))
		must(s.takeClientActions(ctx, st))
		for range 500 {
			if e, _ = st.EntryByID(ctx, e.ID); e.State != tenant.EntryRunning {
				return e
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("still running: %+v", e)
		return e
	}
	refused := func(name string, e tenant.Entry, message string) {
		t.Helper()
		if e.State != tenant.EntryFailed || e.Message != message || e.Link != "" {
			t.Errorf("%s: %+v", name, e)
		}
	}
	refused("off", ask("alice", tenant.ActionExport, ""), tenant.BackupRefused)
	set.Export = true
	must(st.SavePortalSettings(ctx, set))
	refused("a collaborator", ask("helper", tenant.ActionExport, ""), tenant.BackupRefused)
	release, err := s.Keys.Take(ctx, server)
	must(err)
	refused("server in use", ask("alice", tenant.ActionExport, ""), tenant.BackupRefused)
	release()
	if p.n != 0 || len(p.files["11"]) != 1 {
		t.Fatalf("something was done: %+v", p.files)
	}

	e := ask("alice", tenant.ActionExport, "")
	x, err := st.Export(ctx, e.ID)
	must(err)
	if e.State != tenant.EntryDone || e.Message != tenant.ExportWhole || x.State != store.ExportReady || x.Server != server || x.By != "client:alice" || x.ExpiresAt == nil || x.Databases != 0 || len(p.files["11"]) != 1 {
		t.Fatalf("%+v\n%+v\n%v", e, x, p.files["11"])
	}
	if got := ask("alice", tenant.ActionDownload, e.ID); got.Message != tenant.BackupLink || !strings.HasSuffix(got.Link, "secret-"+x.Snapshot) {
		t.Errorf("link: %+v", got)
	}
	refused("the export of someone else", ask("helper", tenant.ActionDownload, e.ID), tenant.BackupRefused)
	refused("restored from it", ask("alice", tenant.ActionRestore, e.ID), tenant.BackupRefused)

	now := s.Now()
	later := func(d time.Duration) { at := now.Add(d); s.Now = func() time.Time { return at } }
	later(time.Hour)
	refused("one is there", ask("alice", tenant.ActionExport, ""), tenant.ExportThere)
	must(s.closeExport(ctx, x, "ops", false))
	refused("deleted", ask("alice", tenant.ActionDownload, e.ID), tenant.BackupRefused)

	// It fails halfway: nothing of it stays, and nothing is in the way.
	p.fail = errors.New("node down")
	e = ask("alice", tenant.ActionExport, "")
	refused("node down", e, tenant.ExportFailed)
	if x, err = st.Export(ctx, e.ID); err != nil || x.State != store.ExportDeleted || len(p.files["11"]) != 1 || p.removed[len(p.removed)-1] != baseFolder(x) {
		t.Errorf("%+v, %v, %v", x, err, p.files["11"])
	}
	later(2 * time.Hour)
	p.data.broken["s1_shop"] = errors.New("closed")
	if e = ask("alice", tenant.ActionExport, ""); e.Message != tenant.ExportPartly {
		t.Errorf("a database is missing: %+v", e)
	}
}
