package extension

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/kenyrb974/cairn/sdk/protocol"
)

// An archive comes from anyone: what is unpacked stays in its folder, and
// holds only folders and ordinary files.
func FuzzUnpack(f *testing.F) {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, h := range []tar.Header{{Name: "./bin/", Typeflag: tar.TypeDir}, {Name: "bin/a", Typeflag: tar.TypeReg, Size: 2, Mode: 0o4777}, {Name: "../b", Typeflag: tar.TypeReg}, {Name: "l", Typeflag: tar.TypeSymlink, Linkname: "/etc"}} {
		one := bytes.Buffer{}
		w1 := tar.NewWriter(&one)
		for _, w := range []*tar.Writer{tw, w1} {
			_ = w.WriteHeader(&h)
			_, _ = w.Write(make([]byte, h.Size))
		}
		w1.Close()
		f.Add(one.Bytes())
	}
	tw.Close()
	f.Add(b.Bytes())
	f.Fuzz(func(t *testing.T, raw []byte) {
		var z bytes.Buffer
		w := gzip.NewWriter(&z)
		_, _ = w.Write(raw)
		w.Close()
		top := t.TempDir()
		dir := filepath.Join(top, "in")
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		err := unpack(&z, dir)
		if list, _ := os.ReadDir(top); len(list) != 1 {
			t.Errorf("written outside: %v", list)
		}
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, e error) error {
			if e == nil && !d.IsDir() && !d.Type().IsRegular() {
				t.Errorf("%s is no ordinary file", p)
			}
			return nil
		})
		if err == nil {
			if _, err := treeDigest(dir); err != nil {
				t.Error(err)
			}
		}
	})
}

// Manifests, catalogues and pages are checked before they are used.
func FuzzManifest(f *testing.F) {
	list, _ := filepath.Glob("../../examples/*/cairn-extension.json")
	for _, p := range list {
		raw, _ := os.ReadFile(p)
		f.Add(raw)
	}
	f.Add([]byte(`{"title":"x","blocks":[{"type":"table","columns":["a"],"rows":[["1"]]},{"type":"progress","done":1,"total":2},{"type":"links","links":[{"label":"a","path":"b"}]}]}`))
	f.Fuzz(func(_ *testing.T, raw []byte) {
		_, _ = ParseManifest(raw)
		_, _ = ParseCatalogue(raw)
		var v protocol.View
		if json.Unmarshal(raw, &v) == nil {
			_ = checkView(&v)
			_ = checkPortalView(&v, true, true, nil)
		}
	})
}
