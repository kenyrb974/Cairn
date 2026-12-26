package transfer

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

func zipOf(t *testing.T, fill func(zw *zip.Writer)) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	fill(zw)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func put(zw *zip.Writer, name, body string, mode fs.FileMode) {
	h := &zip.FileHeader{Name: name, Method: zip.Deflate}
	h.SetMode(mode)
	w, _ := zw.CreateHeader(h)
	_, _ = w.Write([]byte(body))
}

// serve gives one file, that can change.
func serve(t *testing.T, body *[]byte) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/file":
			w.Header().Set("Content-Type", "application/octet-stream")
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(*body))
		case "/whole":
			_, _ = w.Write(*body)
		default:
			http.Error(w, "gone", http.StatusForbidden)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// copied sends all that a source has to a new target.
func copied(t *testing.T, src core.Source) (map[string]string, error) {
	t.Helper()
	id, err := src.Snapshot(t.Context(), "")
	if err != nil {
		return nil, err
	}
	want, err := Read(t.Context(), src, id, nil)
	if err != nil {
		return nil, err
	}
	dst := &fakePlace{files: map[string]string{}}
	_, err = Copy(t.Context(), src, id, dst, want, nil, nil, 0, t.TempDir(), nil)
	return dst.files, err
}

func TestArchive(t *testing.T) {
	big := noise(rangeSize + 1000) // more than one piece
	zipped := zipOf(t, func(zw *zip.Writer) {
		put(zw, "srv/big", big, 0o644)
		put(zw, `srv\world\a`, "a", 0o600) // an old Windows tool
		put(zw, "srv/ln", "big", fs.ModeSymlink|0o777)
		put(zw, "other", "x", 0o644)
	})
	tarred := archive(t, entry{name: "./srv/big", body: big}, entry{name: "srv/world/a", body: "a"}, entry{name: "srv/ln", link: "big", typ: '2'}, entry{name: "other", body: "x"})
	all := map[string]string{"srv/big": big, "srv/world/a": "a", "srv/ln": "big", "other": "x"}
	sub := map[string]string{"big": big, "world/a": "a", "ln": "big"}
	for name, raw := range map[string][]byte{"zip": zipped, "tar.gz": tarred} {
		srv := serve(t, &raw)
		for folder, want := range map[string]map[string]string{"": all, "/srv/": sub} {
			src := NewArchive(srv.URL+"/file", folder, http.DefaultTransport)
			if st, err := src.State(t.Context()); err != nil || st.DiskUsed != int64(len(raw)) {
				t.Errorf("%s: %+v, %v", name, st, err)
			}
			if got, err := copied(t, src); err != nil || !maps.Equal(got, want) {
				t.Errorf("%s, folder %q: %d files, %v", name, folder, len(got), err)
			}
		}
		if _, err := copied(t, NewArchive(srv.URL+"/file", "nope", http.DefaultTransport)); err == nil || !strings.Contains(err.Error(), "nope") {
			t.Errorf("%s, a folder that is not there: %v", name, err)
		}
	}
}

func TestArchiveRefusals(t *testing.T) {
	good := zipOf(t, func(zw *zip.Writer) { put(zw, "a", noise(2000), 0o644) })
	locked := zipOf(t, func(zw *zip.Writer) {
		w, _ := zw.CreateRaw(&zip.FileHeader{Name: "a", Flags: 1, CompressedSize64: 3, UncompressedSize64: 3})
		_, _ = w.Write([]byte("abc"))
	})
	damaged := bytes.Clone(good)
	damaged[500] ^= 1
	outside := zipOf(t, func(zw *zip.Writer) { put(zw, `..\..\etc\passwd`, "x", 0o644) })
	for name, c := range map[string]struct {
		raw        []byte
		path, want string
	}{
		"a page":          {[]byte("<html>"), "/file", ErrArchive.Error()},
		"empty":           {nil, "/file", ""},
		"password":        {locked, "/file", "mot de passe"},
		"damaged":         {damaged, "/file", ""},
		"cut":             {good[:1500], "/file", "illisible"},
		"outside":         {outside, "/file", "chemin refusé"},
		"zip, no pieces":  {good, "/whole", "par morceaux"},
		"expired address": {good, "/gone?token=s3cret", "expiré"},
	} {
		_, err := copied(t, NewArchive(serve(t, &c.raw).URL+c.path, "", http.DefaultTransport))
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Replaced by another file in the middle of a transfer.
	raw := bytes.Clone(good)
	src := NewArchive(serve(t, &raw).URL+"/file", "", http.DefaultTransport)
	id, _ := src.Snapshot(t.Context(), "")
	raw = append(raw, 0)
	if ok, err := src.HasSnapshot(t.Context(), id); ok || err != nil {
		t.Errorf("changed: %v, %v", ok, err)
	}
	if _, err := src.OpenSnapshot(t.Context(), id); err == nil {
		t.Error("changed, yet opened")
	}
	// The local network stays closed, and the address out of the error.
	_, err := NewArchive(serve(t, &raw).URL+"/file?token=s3cret", "", PublicTransport()).State(t.Context())
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("local network: %v", err)
	}
}
