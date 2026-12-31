package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

func TestBackupReadsShown(t *testing.T) {
	s, st, _, _, to, _ := moveServer(t)
	ctx := t.Context()
	inv, _, err := s.loadInventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	next := *inv
	next.CollectedAt = s.Now()
	next.Backups = append(next.Backups, core.Backup{Ref: core.SourceRef{System: "s3", Instance: "b2", ID: "a.tar.gz"}, Name: "a.tar.gz", Status: core.BackupOK, Verified: "failed", CreatedAt: s.Now(), Target: &to.Ref})
	next.Sources = append(next.Sources, core.SourceInfo{Name: "b2", System: "s3", Kind: core.KindBackup, OK: true})
	b := next.Backups[len(next.Backups)-1]
	if err := st.SaveInventory(ctx, &next); err != nil {
		t.Fatal(err)
	}
	ops := loginAs(t, st, handler(t, s), "ops")
	check := store.BackupCheck{Target: to.Ref.String(), Backup: b.Ref.String(), Made: b.CreatedAt.Truncate(time.Millisecond), At: s.Now(), State: store.BackupDamaged, Detail: "Le fichier est coupé <b>avant</b> sa fin."}
	_ = st.SaveBackupCheck(ctx, check)
	_ = st.SaveBackupCheck(ctx, store.BackupCheck{Target: "pterodactyl:x:gone", State: store.BackupDamaged, Detail: "ailleurs"})
	res, body := ops.get("/infra/sauvegardes")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Abîmée") || strings.Count(body, "coupé &lt;b&gt;avant") != 2 || !strings.Contains(body, "Vérification ratée") || strings.Contains(body, "ailleurs") {
		t.Errorf("damaged: %d", res.StatusCode)
	}
	check.State, check.Files = store.BackupSound, 12
	_ = st.SaveBackupCheck(ctx, check)
	if _, body = ops.get("/infra/sauvegardes"); strings.Contains(body, "Abîmée") || !strings.Contains(body, "Lue par Cairn le") {
		t.Error("sound")
	}
}
