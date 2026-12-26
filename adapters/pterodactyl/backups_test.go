package pterodactyl

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

func clientPanel(t *testing.T, adminAll bool, backups string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method %s", r.Method)
		}
		var file string
		switch r.URL.Path {
		case "/api/client":
			if r.URL.Query().Get("type") == "admin-all" && !adminAll {
				w.Write([]byte(`{"object":"list","data":[],"meta":{"pagination":{"total":0,"count":0,"per_page":100,"current_page":1,"total_pages":1}}}`))
				return
			}
			file = "servers.json"
		case "/api/client/servers/00000001/backups":
			file = "backups_00000001.json"
		case "/api/client/servers/00000003/backups":
			if backups == "" { // suspended: the answer of Pterodactyl 1.x and 2.0
				w.WriteHeader(http.StatusConflict)
				w.Write([]byte(`{"errors":[{"code":"ServerStateConflictException","status":"409","detail":"This server is currently suspended and the functionality requested is unavailable."}]}`))
				return
			}
			file = backups
		default:
			t.Errorf("unexpected %s", r.URL)
			http.NotFound(w, r)
			return
		}
		b, _ := os.ReadFile("../../testdata/pterodactyl/v1/client/" + file)
		w.Write(b)
	}))
}

// The responses come from a real panel (see testdata/README.md).
func TestBackupsFromClientAPI(t *testing.T) {
	for _, admin := range []bool{true, false} {
		a, p := collectBackups(t, admin, "backups_00000003.json")
		if len(p.Backups) != 1 {
			t.Fatalf("admin=%v backups = %+v", admin, p.Backups)
		}
		ok := p.Backups[0]
		if ok.Status != core.BackupOK || ok.Protected || ok.Size != 123109871 || ok.Location != "texte-14 (00000003)" ||
			!ok.CreatedAt.Equal(time.Date(2026, 12, 24, 8, 43, 10, 0, time.UTC)) {
			t.Errorf("ok = %+v", ok)
		}
		if ok.Hint != (core.BackupHint{Kind: core.HintServerUUID, ID: "00000003-0000-4000-8000-000000000003", Instance: "eu"}) {
			t.Errorf("hint = %+v", ok.Hint)
		}
		if ok.Ref.System != "pterodactyl-backups" || a.Kind() != core.KindBackup {
			t.Errorf("ref = %+v", ok.Ref)
		}
	}
}

// Handwritten: the real panel had no locked, failed or running backup.
func TestBackupStatuses(t *testing.T) {
	_, p := collectBackups(t, true, "cas-limites/backups_statuts.json")
	if len(p.Backups) != 3 {
		t.Fatalf("backups = %+v", p.Backups)
	}
	ok, failed, running := p.Backups[0], p.Backups[1], p.Backups[2]
	if ok.Status != core.BackupOK || !ok.Protected || ok.Size != 524288000 {
		t.Errorf("ok = %+v", ok)
	}
	if failed.Status != core.BackupFailed || running.Status != core.BackupRunning {
		t.Errorf("failed = %+v running = %+v", failed, running)
	}
}

// The panel refuses the backups of a suspended server: the others are read.
func TestBackupsOfASuspendedServer(t *testing.T) {
	_, p := collectBackups(t, true, "")
	want := core.BackupHint{Kind: core.HintServerUUID, ID: "00000003-0000-4000-8000-000000000003", Instance: "eu"}
	if len(p.UnreadBackups) != 1 || p.UnreadBackups[0] != want || len(p.Warnings) != 1 || p.Warnings[0] != Unread {
		t.Errorf("unread %+v, warnings %q", p.UnreadBackups, p.Warnings)
	}
}

// collectBackups reads a panel whose server 00000003 has the given backups.
func collectBackups(t *testing.T, admin bool, backups string) (*BackupAdapter, *core.Partial) {
	t.Helper()
	srv := clientPanel(t, admin, backups)
	defer srv.Close()
	a, err := NewBackups("eu-sauv", "pterodactyl", srv.URL, "ptlc_x", "", "eu", 0)
	if err != nil {
		t.Fatal(err)
	}
	a.WithClient(httpx.New(nil))
	p, err := a.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return a, p
}
