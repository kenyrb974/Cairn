package localdir

import (
	"context"
	"testing"
	"testing/fstest"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

func TestCollectListsFiles(t *testing.T) {
	when := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
	fsys := fstest.MapFS{
		"pve/dump/vzdump-qemu-100-2026_12_14-03_00_02.vma.zst": {Data: make([]byte, 42), ModTime: when},
		"pve/dump/vzdump-qemu-100-2026_12_14-03_00_02.log":     {Data: []byte("log"), ModTime: when},
		"wings/0d5b1c2e-1111-4222-8333-944445555666/a.tar.gz":  {Data: []byte("x"), ModTime: when},
		".hidden/secret.tar.gz":                                {Data: []byte("x"), ModTime: when},
		"site.sql.gz":                                          {Data: []byte("x"), ModTime: when},
	}
	p, err := New("nas", "", "pve", 0).WithFS(fsys).Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Backups) != 4 {
		t.Fatalf("backups = %+v", p.Backups)
	}
	got := map[string]core.Backup{}
	for _, b := range p.Backups {
		got[b.Ref.ID] = b
	}
	vz := got["pve/dump/vzdump-qemu-100-2026_12_14-03_00_02.vma.zst"]
	if vz.Size != 42 || vz.Location != "pve/dump" || !vz.CreatedAt.Equal(when) || vz.Status != core.BackupOK {
		t.Errorf("vzdump = %+v", vz)
	}
	if vz.Hint != (core.BackupHint{Kind: core.HintVMID, ID: "100", Instance: "pve"}) {
		t.Errorf("hint = %+v", vz.Hint)
	}
	if h := got["wings/0d5b1c2e-1111-4222-8333-944445555666/a.tar.gz"].Hint; h.Kind != core.HintServerUUID {
		t.Errorf("wings hint = %+v", h)
	}
	if got["site.sql.gz"].Location != "" {
		t.Errorf("root location = %q", got["site.sql.gz"].Location)
	}
}

func TestMissingFolderFails(t *testing.T) {
	if _, err := New("nas", "/does/not/exist", "", 0).Collect(context.Background()); err == nil {
		t.Fatal("expected error")
	}
}
