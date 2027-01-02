package proxmox

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// Its description says that "shared" is a boolean and that a size may be an
// estimate, under another name.
func TestOtherWritings(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/content") {
			w.Write([]byte(`{"data":[{"volid":"nas:backup/vzdump-qemu-100-2026_12_14-03_00_02.vma.zst","ctime":1,"approximate-size":4096,"vmid":"100"}]}`))
			return
		}
		one := `{"id":"storage/%s/nas","type":"storage","node":"%s","storage":"nas","shared":true,"status":"available","content":"backup","disk":1,"maxdisk":2}`
		w.Write([]byte(`{"data":[` + strings.ReplaceAll(one, "%s", "a") + `,` + strings.ReplaceAll(one, "%s", "b") + `]}`))
	}))
	defer srv.Close()
	a, err := NewBackups("pve", srv.URL, "cairn@pve!ro=secret", "", "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := a.Collect(t.Context()); err != nil || len(p.Backups) != 1 || p.Backups[0].Size != 4096 || p.Backups[0].Hint.ID != "100" {
		t.Errorf("backups: %+v %v", p, err)
	}
	if u, err := a.Usage(t.Context()); err != nil || len(u) != 1 || u[0].Ref.ID != "storage/nas" {
		t.Errorf("usage: %+v %v", u, err)
	}
}

func TestBackupsListsEachSharedStorageOnce(t *testing.T) {
	routes := map[string]string{
		"/api2/json/cluster/resources?type=storage":                  "cluster_storage.json",
		"/api2/json/nodes/pve1/storage/local/content?content=backup": "content_pve1_local.json",
		"/api2/json/nodes/pve1/storage/nas/content?content=backup":   "content_pve1_nas.json",
	}
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodGet {
			t.Errorf("method %s", r.Method)
		}
		file, ok := routes[r.URL.RequestURI()]
		if !ok {
			t.Errorf("unexpected %s", r.URL.RequestURI())
			http.NotFound(w, r)
			return
		}
		b, _ := os.ReadFile("../../testdata/proxmox/v8/" + file)
		w.Write(b)
	}))
	defer srv.Close()
	a, err := NewBackups("pve-sauv", srv.URL, "cairn@pve!ro=secret", "", "", "pve", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	a.WithClient(httpx.New(nil))
	p, err := a.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if calls != 3 || len(p.Backups) != 2 {
		t.Fatalf("calls = %d, backups = %+v", calls, p.Backups)
	}
	if len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "local (pve2)") {
		t.Errorf("a storage that cannot be read is not told: %q", p.Warnings)
	}
	vm, ct := p.Backups[0], p.Backups[1]
	if vm.Location != "pve1/local" || vm.Name != "vzdump-qemu-100-2026_12_14-03_00_02.vma.zst" || !vm.Protected || vm.Size != 3221225472 {
		t.Errorf("vm = %+v", vm)
	}
	if vm.Hint != (core.BackupHint{Kind: core.HintVMID, ID: "100", Instance: "pve"}) {
		t.Errorf("hint = %+v", vm.Hint)
	}
	if ct.Location != "nas" || ct.Verified != "ok" || !ct.CreatedAt.Equal(time.Date(2026, 12, 13, 3, 3, 20, 0, time.UTC)) {
		t.Errorf("ct = %+v", ct)
	}
	if a.Kind() != core.KindBackup || a.MaxAge() != 24*time.Hour {
		t.Error("kind or max age")
	}
}

// An unfinished backup, and a token without any right, as the code of
// Proxmox VE answers them (PBSPlugin.pm, cluster/resources).
func TestBackupsNotTakenForGood(t *testing.T) {
	storages := `{"data":[]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/content") {
			w.Write([]byte(`{"data":[{"volid":"pbs:backup/vm/100/2026-12-31T20:39:10Z","content":"backup","ctime":1798749550,"size":1,"vmid":100,"format":"pbs-vm","subtype":"qemu"}]}`))
			return
		}
		w.Write([]byte(storages))
	}))
	defer srv.Close()
	a, _ := NewBackups("s", srv.URL, "cairn@pve!ro=secret", "", "", "", 0)
	a.WithClient(httpx.New(nil))
	if p, err := a.Collect(t.Context()); err == nil || !strings.Contains(err.Error(), "PVEDatastoreUser") {
		t.Errorf("no right: %+v %v", p, err)
	}
	storages = `{"data":[{"storage":"pbs","node":"pve1","status":"available","content":"backup","shared":1}]}`
	p, err := a.Collect(t.Context())
	if err != nil || len(p.Backups) != 1 || p.Backups[0].Status != core.BackupRunning {
		t.Errorf("%+v %v", p, err)
	}
}

func TestBackupsUnknownStorage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := os.ReadFile("../../testdata/proxmox/v8/cluster_storage.json")
		w.Write(b)
	}))
	defer srv.Close()
	a, _ := NewBackups("s", srv.URL, "cairn@pve!ro=secret", "", "nope", "", 0)
	a.WithClient(httpx.New(nil))
	if _, err := a.Collect(context.Background()); err == nil {
		t.Fatal("expected error")
	}
}
