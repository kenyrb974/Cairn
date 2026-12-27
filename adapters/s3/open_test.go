package s3

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

func TestOpenBackup(t *testing.T) {
	var ranged bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
			t.Error("not signed")
		}
		switch r.URL.EscapedPath() {
		case "/bucket/pve/a%20b%2B1.tar.gz":
			w.Header().Set("Etag", `"e1"`)
			ranged = r.Header.Get("Range") != ""
			http.ServeContent(w, r, "", time.Time{}, strings.NewReader("0123456789"))
		case "/bucket/pve/whole.tar.gz":
			io.WriteString(w, "0123456789") // knows no range
		case "/bucket/pve/closed.tar.gz":
			w.WriteHeader(http.StatusForbidden)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	a, err := New(Options{Name: "b2", Endpoint: srv.URL, Bucket: "bucket", Prefix: "pve/", AccessKey: "k", SecretKey: "s"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		from, to int64
		want     string
	}{{0, 0, "0123456789"}, {0, 4, "0123"}, {4, 7, "456"}, {8, 0, "89"}} {
		p, err := a.OpenBackup(t.Context(), "pve/a b+1.tar.gz", c.from, c.to)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(p.Body)
		p.Body.Close()
		if string(got) != c.want || p.Size != 10 || !strings.Contains(p.Mark, "e1") || ranged != (c.from+c.to > 0) {
			t.Errorf("%d..%d: %q, %+v", c.from, c.to, got, p)
		}
	}
	for id, want := range map[string]error{"pve/closed.tar.gz": ErrNoRead, "pve/gone.tar.gz": core.ErrBackupGone, "other/a.tar.gz": nil, "": nil} {
		if _, err := a.OpenBackup(t.Context(), id, 0, 0); err == nil || want != nil && !errors.Is(err, want) {
			t.Errorf("%q: %v", id, err)
		}
	}
	if _, err := a.OpenBackup(t.Context(), "pve/whole.tar.gz", 4, 7); err == nil {
		t.Error("the whole file taken for a part of it")
	}
}
