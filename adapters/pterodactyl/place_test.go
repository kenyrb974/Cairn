package pterodactyl

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// The panel gives the same state after a restore that failed: only the
// activity of the server tells. Events as Pterodactyl 1.15 writes them.
func TestRestoreIsConfirmed(t *testing.T) {
	event := func(name string, sec int) string {
		return fmt.Sprintf(`{"attributes":{"event":%q,"timestamp":"2026-12-26T10:00:%02d+00:00"}}`, name, sec)
	}
	const start, done, failed = "server:backup.restore", "server:backup.restore-complete", "server.backup.restore-failed"
	for name, c := range map[string]struct {
		events string
		code   int
		want   error
	}{
		"done":                        {event(done, 9) + "," + event(start, 5), 200, nil},
		"done in the same second":     {event(start, 5) + "," + event(done, 5), 200, nil},
		"failed":                      {event(failed, 9) + "," + event(start, 5), 200, core.ErrFailedThere},
		"only the one before is told": {event(start, 9) + "," + event(done, 5) + "," + event(start, 1), 200, core.ErrUnconfirmed},
		"nothing":                     {"", 200, core.ErrUnconfirmed},
		"not allowed to read it":      {"", 403, core.ErrUnconfirmed},
	} {
		reads := 0
		mux := http.NewServeMux()
		mux.HandleFunc("POST /api/client/servers/u/backups/b/restore", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
		mux.HandleFunc("GET /api/client/servers/u", func(w http.ResponseWriter, _ *http.Request) {
			switch reads++; reads {
			case 1:
				_, _ = w.Write([]byte(`{"attributes":{"status":"restoring_backup"}}`))
			case 2: // busy for a moment
				w.WriteHeader(http.StatusForbidden)
			default:
				_, _ = w.Write([]byte(`{"attributes":{"status":null}}`))
			}
		})
		mux.HandleFunc("GET /api/client/servers/u/activity", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("sort") != "-timestamp" || r.URL.Query().Get("filter[event]") != "backup.restore" {
				t.Errorf("asked for %s", r.URL)
			}
			w.WriteHeader(c.code)
			_, _ = w.Write([]byte(`{"data":[` + c.events + `]}`))
		})
		srv := httptest.NewServer(mux)
		if err := fakePlace(srv.URL).RestoreSnapshot(t.Context(), "b"); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
		srv.Close()
	}
}

func fakePlace(base string) *place {
	c := &httpx.Client{HTTP: http.DefaultClient}
	return &place{a: &Adapter{baseURL: base, power: c}, srv: core.Server{UUID: "u"}, slow: c, raw: http.DefaultClient, wait: time.Millisecond}
}

func TestSnapshots(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"attributes":{"uuid":"a","is_successful":true,"is_locked":true,"created_at":"2026-12-26T10:00:00+00:00","completed_at":"2026-12-26T10:01:00+00:00"}},
			{"attributes":{"uuid":"b","is_successful":true,"created_at":"2026-12-26T11:00:00+00:00","completed_at":null}},
			{"attributes":{"uuid":"c","is_successful":false,"created_at":"2026-12-26T12:00:00+00:00","completed_at":"2026-12-26T12:01:00+00:00"}}],"meta":{"pagination":{"total_pages":1}}}`))
	}))
	defer srv.Close()
	l, err := fakePlace(srv.URL).Snapshots(t.Context())
	if err != nil || len(l) != 3 || !l[0].Good || !l[0].Locked || l[0].At.Hour() != 10 || l[1].Good || l[2].Good || l[1].Locked {
		t.Errorf("%+v, %v", l, err)
	}
}

// The panel only toggles.
func TestSetSnapshotLock(t *testing.T) {
	for name, c := range map[string]struct {
		is, want bool
		meddled  bool // someone else toggles in between
		posts    int
		err      error
	}{
		"protect":          {false, true, false, 1, nil},
		"already":          {true, true, false, 0, nil},
		"open":             {true, false, false, 1, nil},
		"already open":     {false, false, false, 0, nil},
		"at the same time": {false, true, true, 1, core.ErrFailedThere},
	} {
		locked, posts := c.is, 0
		show := func(w http.ResponseWriter) {
			_, _ = fmt.Fprintf(w, `{"attributes":{"uuid":"b","is_locked":%v}}`, locked)
		}
		mux := http.NewServeMux()
		mux.HandleFunc("GET /api/client/servers/u/backups/b", func(w http.ResponseWriter, _ *http.Request) { show(w); locked = locked != c.meddled })
		mux.HandleFunc("POST /api/client/servers/u/backups/b/lock", func(w http.ResponseWriter, _ *http.Request) { posts++; locked = !locked; show(w) })
		srv := httptest.NewServer(mux)
		if err := fakePlace(srv.URL).SetSnapshotLock(t.Context(), "b", c.want); !errors.Is(err, c.err) || posts != c.posts || err == nil && locked != c.want {
			t.Errorf("%s: %v, %d orders, locked %v", name, err, posts, locked)
		}
		srv.Close()
	}
}

func TestSnapshotURL(t *testing.T) {
	for given, ok := range map[string]bool{
		"https://node.example.net:8080/download/backup?token=x": true,
		"javascript:alert(1)":            false,
		"//node.example.net/x":           false,
		"https://a:b@node.example.net/x": false,
		"":                               false,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprintf(w, `{"attributes":{"url":%q}}`, given)
		}))
		if got, err := fakePlace(srv.URL).SnapshotURL(t.Context(), "b"); (err == nil) != ok || ok && got != given {
			t.Errorf("%q: %q, %v", given, got, err)
		}
		srv.Close()
	}
}

// Only the folder named goes, and never the whole server.
func TestRemoveFolder(t *testing.T) {
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sent = append(sent, r.URL.Path+" "+string(b))
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	p := fakePlace(srv.URL)
	for _, bad := range []string{"", "/", ".", "a/../..", "../"} {
		if err := p.RemoveFolder(t.Context(), bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if err := p.RemoveFolder(t.Context(), "cairn-bases-x/shop"); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || !strings.HasSuffix(sent[0], `/files/delete {"files":["cairn-bases-x/shop"],"root":"/"}`) {
		t.Errorf("%v", sent)
	}
}

func TestPathsAndTopNames(t *testing.T) {
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/client/servers/u/files/list" && r.URL.Query().Get("directory") == "/" {
			_, _ = w.Write([]byte(`{"data":[{"attributes":{"name":"world","is_file":false}},{"attributes":{"name":"eula.txt","is_file":true}}]}`))
			return
		}
		b, _ := io.ReadAll(r.Body)
		sent = append(sent, r.URL.Path+" "+string(b))
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	p := fakePlace(srv.URL)
	if names, err := p.TopNames(t.Context()); err != nil || strings.Join(names, ",") != "world,eula.txt" {
		t.Errorf("%q, %v", names, err)
	}
	if err := p.RemovePaths(t.Context(), []string{"world/r.1.1.mca", "a/../.."}); err == nil || len(sent) != 0 {
		t.Errorf("a bad path: %v, %v", err, sent)
	}
	if err := p.RemovePaths(t.Context(), nil); err != nil || len(sent) != 0 {
		t.Errorf("nothing to delete: %v, %v", err, sent)
	}
	if err := p.RemovePaths(t.Context(), []string{"world/r.1.1.mca", "old"}); err != nil || len(sent) != 1 || !strings.HasSuffix(sent[0], `/files/delete {"files":["world/r.1.1.mca","old"],"root":"/"}`) {
		t.Errorf("%v, %v", err, sent)
	}
}

// The panel only says "500" when Wings refuses a store on a private address.
func TestRestoreFromAPrivateStore(t *testing.T) {
	for name, c := range map[string]struct {
		system, store string
		said          bool
	}{
		"private store":  {"pelican", "http://127.0.0.1:3900/panel/b?X-Amz-Signature=secret", true},
		"public store":   {"pelican", "https://203.0.113.9/panel/b", false},
		"other panel":    {"pterodactyl", "http://127.0.0.1:3900/panel/b", false},
		"no link at all": {"pelican", "", false},
	} {
		mux := http.NewServeMux()
		mux.HandleFunc("POST /api/client/servers/u/backups/b/restore", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
		mux.HandleFunc("GET /api/client/servers/u/backups/b/download", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprintf(w, `{"attributes":{"url":%q}}`, c.store)
		})
		srv := httptest.NewServer(mux)
		p := fakePlace(srv.URL)
		p.a.system = c.system
		err := p.RestoreSnapshot(t.Context(), "b")
		var se *httpx.StatusError
		if !errors.As(err, &se) || strings.Contains(err.Error(), "restore_host_allowlist") != c.said || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", name, err)
		}
		srv.Close()
	}
}
