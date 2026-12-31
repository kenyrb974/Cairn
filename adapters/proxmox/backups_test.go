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
