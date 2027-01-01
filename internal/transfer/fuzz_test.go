package transfer

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

type oneFile []byte

func (o oneFile) OpenBackup(_ context.Context, _ string, from, to int64) (core.BackupPart, error) {
	end := int64(len(o))
	if to > 0 {
		end = min(to, end)
	}
	from = min(from, end)
	return core.BackupPart{Body: io.NopCloser(bytes.NewReader(o[from:end])), Size: int64(len(o)), Mark: "m"}, nil
}

// An archive comes from another provider, or from a customer: whatever it
// holds, it is read or refused, and no name leads out of the server.
func FuzzArchive(f *testing.F) {
	var t1, z1 bytes.Buffer
	gz := gzip.NewWriter(&t1)
	tw := tar.NewWriter(gz)
	for _, h := range []tar.Header{{Name: "./d/", Typeflag: tar.TypeDir}, {Name: "/d/a", Typeflag: tar.TypeReg, Size: 2}, {Name: "d/b", Typeflag: tar.TypeLink, Linkname: "d/a"}, {Name: "d/c", Typeflag: tar.TypeSymlink, Linkname: "../../etc"}} {
		_ = tw.WriteHeader(&h)
		if h.Size > 0 {
			_, _ = tw.Write([]byte("ok"))
		}
	}
	tw.Close()
	gz.Close()
	zw := zip.NewWriter(&z1)
	w, _ := zw.Create(`d\a.txt`)
	_, _ = w.Write([]byte("hello"))
	w, _ = zw.Create("../b")
	_, _ = w.Write([]byte("out"))
	zw.Close()
	f.Add(t1.Bytes(), "", false)
	f.Add(t1.Bytes(), "d", false)
	f.Add(z1.Bytes(), "", true)
	f.Add(z1.Bytes(), "d", true)
	// The raw tar too: gzip would stop almost every change at its checksum.
	zr, _ := gzip.NewReader(bytes.NewReader(t1.Bytes()))
	raw, _ := io.ReadAll(zr)
	f.Add(raw, "", false)
	f.Fuzz(func(t *testing.T, data []byte, folder string, asIs bool) {
		if len(data) > 1<<20 {
			return
		}
		if !asIs && !bytes.HasPrefix(data, []byte{0x1f, 0x8b}) {
			var b bytes.Buffer
			g := gzip.NewWriter(&b)
			_, _ = g.Write(data)
			g.Close()
			data = b.Bytes()
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		src := NewBackup(oneFile(data), "x", folder)
		id, err := src.Snapshot(ctx, "")
		if err != nil {
			return
		}
		list, err := Read(ctx, src, id, func(int64) {})
		if ctx.Err() != nil {
			t.Fatal("never ends")
		}
		if err != nil {
			return
		}
		for name := range list {
			if name != path.Clean(name) || strings.HasPrefix(name, "/") || name == ".." || strings.HasPrefix(name, "../") {
				t.Errorf("name %q", name)
			}
		}
	})
}
