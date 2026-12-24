package pterodactyl

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

func clientPanel(t *testing.T, adminAll bool) *httptest.Server {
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
		case "/api/client/servers/1a7ce997/backups":
			file = "backups_1a7ce997.json"
		case "/api/client/servers/5d2f4e1b/backups":
			file = "backups_5d2f4e1b.json"
		default:
			t.Errorf("unexpected %s", r.URL)
			http.NotFound(w, r)
			return
		}
		b, _ := os.ReadFile("../../testdata/pterodactyl/v1/client/" + file)
		w.Write(b)
	}))
}

func TestBackupsFromClientAPI(t *testing.T) {
	for _, admin := range []bool{true, false} {
		srv := clientPanel(t, admin)
		a, err := NewBackups("eu-sauv", "pterodactyl", srv.URL, "ptlc_x", "", "eu", 0)
		if err != nil {
			t.Fatal(err)
		}
		a.WithClient(httpx.New(nil))
		p, err := a.Collect(context.Background())
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Backups) != 3 {
			t.Fatalf("admin=%v backups = %+v", admin, p.Backups)
		}
		ok, failed, running := p.Backups[0], p.Backups[1], p.Backups[2]
		if ok.Status != core.BackupOK || !ok.Protected || ok.Size != 524288000 || ok.Location != "Survie (1a7ce997)" {
			t.Errorf("ok = %+v", ok)
		}
		if ok.Hint != (core.BackupHint{Kind: core.HintServerUUID, ID: "1a7ce997-259b-452e-8b4e-cecc464142ca", Instance: "eu"}) {
			t.Errorf("hint = %+v", ok.Hint)
		}
		if failed.Status != core.BackupFailed || running.Status != core.BackupRunning {
			t.Errorf("failed = %+v running = %+v", failed, running)
		}
		if ok.Ref.System != "pterodactyl-backups" || a.Kind() != core.KindBackup {
			t.Errorf("ref = %+v", ok.Ref)
		}
	}
}
