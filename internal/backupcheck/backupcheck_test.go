package backupcheck

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

type files map[string][]byte

func (f files) OpenBackup(_ context.Context, id string, from, to int64) (core.BackupPart, error) {
	b, ok := f[id]
	if !ok {
		return core.BackupPart{}, core.ErrBackupGone
	}
	if to == 0 || to > int64(len(b)) {
		to = int64(len(b))
	}
	return core.BackupPart{Body: io.NopCloser(bytes.NewReader(b[from:to])), Size: int64(len(b)), Mark: id}, nil
}

func targz(t *testing.T) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	_ = tw.WriteHeader(&tar.Header{Name: "eula.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 4})
	_, _ = tw.Write([]byte("true"))
	if err := errors.Join(tw.Close(), zw.Close()); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestRun(t *testing.T) {
	good := targz(t)
	bad := bytes.Clone(good)
	bad[len(bad)-7] ^= 1
	disk := files{"a/new.tar.gz": good, "b/new.tar.gz": bad}
	now := time.Date(2026, 12, 31, 2, 0, 0, 0, time.UTC)
	inv := &core.Inventory{}
	add := func(server, id string, size int, age time.Duration) {
		ref := core.SourceRef{System: "pterodactyl", Instance: "p", ID: server}
		if age < time.Hour*2 {
			inv.Servers = append(inv.Servers, core.Server{Ref: ref, Name: "Serveur " + server})
		}
		inv.Backups = append(inv.Backups, core.Backup{Ref: core.SourceRef{System: "dir", Instance: "nas", ID: id}, Name: id, Size: int64(size),
			CreatedAt: now.Add(-age).Add(123456), Status: core.BackupOK, Target: &ref})
	}
	add("a", "a/new.tar.gz", len(good), time.Hour)
	add("a", "a/old.tar.gz", 5, 9*time.Hour)
	add("b", "b/new.tar.gz", len(bad), time.Hour)
	add("c", "c/gone.tar.gz", 50, time.Hour)
	add("d", "d/huge.tar.gz", 5000, time.Hour)
	st := memory.New()
	_ = st.SaveBackupCheck(t.Context(), store.BackupCheck{Target: "pterodactyl:p:deleted"})
	r := &Runner{Store: st, Max: 1000, Now: func() time.Time { return now },
		Adapter: func(name string) (any, bool) { return disk, name == "nas" }}
	res, err := r.Run(t.Context(), inv)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]store.BackupCheckState{}
	for _, c := range res.Checks {
		got[c.Target[len(c.Target)-1:]] = c.State
	}
	if len(got) != 4 || got["a"] != store.BackupSound || got["b"] != store.BackupDamaged || got["c"] != store.BackupUnread || got["d"] != store.BackupUnread || res.Left != 0 {
		t.Errorf("checks: %+v", res)
	}
	if txt := res.Text(time.UTC); !strings.Contains(txt, "Serveur b, sauvegarde du 31/12/2026 01:00 : ABÎMÉE") {
		t.Error(txt)
	}
	list, _ := st.BackupChecks(t.Context())
	if len(list) != 4 {
		t.Errorf("a deleted server is still there: %+v", list)
	}

	// The next inventory says it, and a file that changed is not the same.
	Apply(inv, list)
	if inv.Backups[0].Verified != "ok" || inv.Backups[1].Verified != "" || inv.Backups[2].Verified != "failed" || inv.Backups[3].Verified != "" {
		t.Errorf("applied: %+v", inv.Backups)
	}
	// Only what could not be read is tried again.
	if res, _ = r.Run(t.Context(), inv); len(res.Checks) != 2 {
		t.Errorf("second run: %+v", res.Checks)
	}
	now = now.Add(again + time.Hour)
	if res, _ = r.Run(t.Context(), inv); len(res.Checks) != 4 {
		t.Errorf("a month later: %+v", res.Checks)
	}
	inv.Backups[2].Size++
	inv.Backups[2].Verified = ""
	Apply(inv, list)
	if inv.Backups[2].Verified != "" {
		t.Error("a replaced file kept the result of the old one")
	}
}

func TestBudget(t *testing.T) {
	good := targz(t)
	now := time.Now()
	inv, disk := &core.Inventory{}, files{}
	for _, n := range []string{"a", "b", "c"} {
		ref := core.SourceRef{System: "pterodactyl", Instance: "p", ID: n}
		disk[n+".tar.gz"] = good
		inv.Servers = append(inv.Servers, core.Server{Ref: ref})
		inv.Backups = append(inv.Backups, core.Backup{Ref: core.SourceRef{System: "s3", Instance: "s", ID: n + ".tar.gz"}, Name: n + ".tar.gz", Size: int64(len(good)), CreatedAt: now, Status: core.BackupOK, Target: &ref})
	}
	r := &Runner{Store: memory.New(), Max: int64(2*len(good) + 1), Now: time.Now, Adapter: func(string) (any, bool) { return disk, true }}
	for i, want := range [][2]int{{2, 1}, {1, 0}, {0, 0}} {
		res, err := r.Run(t.Context(), inv)
		if err != nil || len(res.Checks) != want[0] || res.Left != want[1] {
			t.Errorf("run %d: %+v, %v", i, res, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r.Store = memory.New()
	if res, err := r.Run(ctx, inv); err != nil || len(res.Checks) != 0 || res.Left != 3 {
		t.Errorf("stopped: %+v, %v", res, err)
	}
}
