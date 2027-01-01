package gdrive

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

func TestOpenBackup(t *testing.T) {
	_, js := testKey(t)
	const content = "0123456789"
	scopes := map[string]int{}
	modified, ranges := "2026-12-14T03:00:02.000Z", true
	refuse := func(w http.ResponseWriter, code int, reason string) {
		w.WriteHeader(code)
		io.WriteString(w, `{"error":{"code":403,"errors":[{"reason":"`+reason+`"}]}}`)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		raw, _ := base64.RawURLEncoding.DecodeString(strings.Split(r.Form.Get("assertion"), ".")[1])
		var c struct{ Scope string }
		json.Unmarshal(raw, &c)
		scopes[c.Scope]++
		json.NewEncoder(w).Encode(map[string]any{"access_token": c.Scope, "expires_in": 3599})
	})
	mux.HandleFunc("GET /drive/v3/files", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+Scope {
			t.Error("the list asked with more rights than it needs")
		}
		io.WriteString(w, `{"files":[]}`)
	})
	mux.HandleFunc("GET /drive/v3/files/{id}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+ReadScope || r.FormValue("supportsAllDrives") != "true" {
			t.Errorf("%s: %s", r.URL, r.Header.Get("Authorization"))
		}
		media := r.FormValue("alt") == "media"
		switch id := r.PathValue("id"); {
		case id == "gone":
			refuse(w, http.StatusNotFound, "notFound")
		case id == "closed":
			if media {
				t.Error("asked though it cannot be downloaded")
			}
			io.WriteString(w, `{"size":"10","capabilities":{"canDownload":false}}`)
		case id == "trashed":
			io.WriteString(w, `{"size":"10","trashed":true}`)
		case id == "busy":
			refuse(w, http.StatusForbidden, "userRateLimitExceeded")
		case id == "abuse" && media:
			refuse(w, http.StatusForbidden, "cannotDownloadAbusiveFile")
		case !media:
			io.WriteString(w, `{"size":"10","md5Checksum":"abc","modifiedTime":"`+modified+`","capabilities":{"canDownload":true}}`)
		case ranges:
			http.ServeContent(w, r, "", time.Time{}, strings.NewReader(content))
		default:
			io.WriteString(w, content)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	a, err := New(Options{Name: "drive", BaseURL: srv.URL, Folder: "root", Key: js})
	if err != nil {
		t.Fatal(err)
	}
	c := httpx.New(nil)
	c.MaxRetries = 0
	a.WithClient(c).WithTokenURL(srv.URL + "/token")
	if _, err := a.Collect(t.Context()); err != nil || scopes[ReadScope] != 0 || scopes[Scope] != 1 {
		t.Fatalf("%v, %v", err, scopes)
	}
	mark := ""
	for _, c := range []struct {
		from, to int64
		want     string
	}{{0, 0, content}, {0, 4, "0123"}, {4, 7, "456"}, {8, 0, "89"}} {
		p, err := a.OpenBackup(t.Context(), "good", c.from, c.to)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(p.Body)
		p.Body.Close()
		if string(got) != c.want || p.Size != 10 || mark != "" && p.Mark != mark {
			t.Errorf("%d..%d: %q, %+v", c.from, c.to, got, p)
		}
		mark = p.Mark
	}
	if scopes[ReadScope] != 1 {
		t.Errorf("tokens: %v", scopes)
	}
	modified = "2026-12-15T03:00:02.000Z" // replaced, same identifier
	if p, err := a.OpenBackup(t.Context(), "good", 0, 0); err != nil || p.Mark == mark {
		t.Errorf("another file with the same mark: %v", err)
	}
	for id, want := range map[string]error{"gone": core.ErrBackupGone, "trashed": core.ErrBackupGone, "closed": ErrNoRead, "busy": ErrQuota, "abuse": ErrAbuse, "../x": nil, "a?b": nil, "": nil} {
		if _, err := a.OpenBackup(t.Context(), id, 0, 0); err == nil || want != nil && !errors.Is(err, want) {
			t.Errorf("%q: %v", id, err)
		}
	}
	ranges = false
	if _, err := a.OpenBackup(t.Context(), "good", 4, 7); err == nil {
		t.Error("the whole file taken for a part of it")
	}
}
