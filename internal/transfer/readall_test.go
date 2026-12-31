package transfer

import (
	"archive/zip"
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

func TestReadAll(t *testing.T) {
	good := archive(t, entry{name: "server.properties", body: "port=1"}, entry{name: "world/level.dat", body: string(bytes.Repeat([]byte("0123456789"), 9000))})
	flipped := bytes.Clone(good)
	flipped[len(flipped)-6] ^= 0xff // its checksum
	zipped := zipOf(t, func(zw *zip.Writer) { put(zw, "a.txt", "one", 0o644) })
	badZip := bytes.Clone(zipped)
	i := bytes.Index(badZip, []byte("a.txt"))
	badZip[i+5] ^= 0xff // what it holds
	for name, c := range map[string]struct {
		body    []byte
		damaged bool
		files   int
	}{
		"sound":            {good, false, 2},
		"checksum":         {flipped, true, 0},
		"stored cut":       {good[:len(good)-20], true, 0},
		"zip":              {zipped, false, 1},
		"zip changed":      {badZip, true, 0},
		"zip without list": {zipped[:len(zipped)-30], true, 0},
	} {
		srv := serve(t, &c.body)
		src := NewArchive(srv.URL+"/file", "", http.DefaultTransport)
		id, err := src.Snapshot(t.Context(), "")
		if err != nil {
			t.Fatal(err)
		}
		got, err := ReadAll(t.Context(), src, id)
		if errors.Is(err, ErrDamaged) != c.damaged || !c.damaged && (err != nil || got.Files != c.files) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	// Cut on the way: the file itself may be sound.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(good)))
		_, _ = w.Write(good[:len(good)-20])
	}))
	defer srv.Close()
	src := NewArchive(srv.URL, "", http.DefaultTransport)
	id, err := src.Snapshot(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReadAll(t.Context(), src, id); err == nil || errors.Is(err, ErrDamaged) {
		t.Errorf("cut on the way: %v", err)
	}
}
