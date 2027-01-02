package pufferpanel

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

func TestBackups(t *testing.T) {
	answer, code := string(fixture(t, "backups.json")), http.StatusOK
	a := panel(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/api/servers/srvalice/backup":
			w.WriteHeader(code)
			_, _ = w.Write([]byte(answer))
		case "/api/servers/srvdeux/backup":
			w.WriteHeader(http.StatusNotFound) // deleted meanwhile
		case "/api/servers/srvseul/backup", "/api/servers/srvbruno/backup":
			_, _ = w.Write([]byte(`[]`))
		default:
			return false
		}
		return true
	})
	for link, linked := range map[string]bool{"": true, "jeux": true, "autre": false} {
		b := &BackupAdapter{Adapter: a, link: link, maxAge: time.Hour}
		p, err := b.Collect(t.Context())
		if err != nil || len(p.Backups) != 1 {
			t.Fatalf("%+v, %v", p, err)
		}
		got := p.Backups[0]
		if got.Ref.String() != "pufferpanel-backups:jeux:1" || got.Name != "avant-maj" || got.Status != core.BackupOK || got.CreatedAt.Year() != 2027 || got.Size != 0 {
			t.Errorf("%+v", got)
		}
		inv := &core.Inventory{Backups: p.Backups, Servers: []core.Server{
			{Ref: a.ref("srvalice")}, {Ref: a.ref("srvdeux")},
			{Ref: core.SourceRef{System: "pterodactyl", Instance: "jeux", ID: "srvalice"}},
		}}
		core.LinkBackups(inv)
		if got := inv.Backups[0].Target; (got != nil) != linked || linked && *got != a.ref("srvalice") {
			t.Errorf("link %q: %v", link, got)
		}
	}
	b := &BackupAdapter{Adapter: a}
	for _, bad := range []string{`null`, `{}`, `[{"name":"x"}]`, `[{"id":3,"name":"x"}]`} {
		answer = bad
		if p, err := b.Collect(t.Context()); err == nil {
			t.Errorf("%s: %+v", bad, p)
		}
	}
	code = http.StatusForbidden
	var se *httpx.StatusError
	if _, err := b.Collect(t.Context()); !errors.As(err, &se) || se.Code != code {
		t.Error(err)
	}
}
