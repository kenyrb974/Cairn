package transfer

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
)

type entry struct {
	name, body, link string
	typ              byte
}

func archive(t *testing.T, list ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range list {
		if e.typ == 0 {
			e.typ = tar.TypeReg
		}
		if err := tw.WriteHeader(&tar.Header{Name: e.name, Typeflag: e.typ, Linkname: e.link, Size: int64(len(e.body)), Mode: 0o644}); err != nil {
			t.Fatal(err)
		}
		io.WriteString(tw, e.body)
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

// fakePlace has one snapshot, and keeps the pieces it receives.
type fakePlace struct {
	core.Place
	snap   []byte
	max    int64
	pieces []int64
	files  map[string]string
	fail   error
}

func (p *fakePlace) OpenSnapshot(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(p.snap)), nil
}

func (p *fakePlace) Unpack(_ context.Context, size int64, r io.Reader) error {
	if p.fail != nil {
		return p.fail
	}
	raw, _ := io.ReadAll(r)
	if int64(len(raw)) != size || p.max > 0 && size > p.max {
		return fmt.Errorf("piece of %d, said %d, limit %d", len(raw), size, p.max)
	}
	p.pieces = append(p.pieces, size)
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		body, _ := io.ReadAll(tr)
		p.files[h.Name] = string(body) + h.Linkname
	}
}

func noise(n int) string { b := make([]byte, n); rand.Read(b); return string(b) }

func TestCopy(t *testing.T) {
	big, a, b := noise(700<<10), noise(300<<10), noise(300<<10)
	src := &fakePlace{snap: archive(t, entry{name: "./world/", typ: tar.TypeDir}, entry{name: "world/a", body: a}, entry{name: "world/b", body: b},
		entry{name: "big", body: big}, entry{name: "zeros", body: strings.Repeat("0", 3<<20)}, entry{name: "same", body: "x"}, entry{name: "empty"},
		entry{name: "ln", link: "big", typ: tar.TypeSymlink}, entry{name: "pipe", typ: tar.TypeFifo})}
	dst := &fakePlace{snap: archive(t, entry{name: "same", body: "x"}, entry{name: "mine", body: "y"}, entry{name: "world/a", body: "old"}), max: 1 << 20, files: map[string]string{}}
	want, err := Read(t.Context(), src, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	have, err := Read(t.Context(), dst, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	var seen int64
	did, err := Copy(t.Context(), src, "", dst, want, have, nil, dst.max, t.TempDir(), func(n int64) { seen = n })
	if err != nil {
		t.Fatal(err)
	}
	if did.Sent != 6 || did.Same != 1 || did.Skipped != 1 || seen != want.Bytes() {
		t.Errorf("%+v, %d of %d", did, seen, want.Bytes())
	}
	if len(dst.pieces) < 2 {
		t.Errorf("pieces: %v", dst.pieces)
	}
	exp := map[string]string{"world/": "", "world/a": a, "world/b": b, "big": big, "zeros": strings.Repeat("0", 3<<20), "empty": "", "ln": "big"}
	if !maps.Equal(dst.files, exp) {
		t.Errorf("received %d files", len(dst.files))
	}
	if wrong, extra := Diff(want, have); len(wrong) != 6 || extra != 1 {
		t.Errorf("diff: %q, %d", wrong, extra)
	}
}

func TestCopyRefusals(t *testing.T) {
	run := func(raw []byte, fail error) error {
		src := &fakePlace{snap: raw}
		want, err := Read(t.Context(), src, "", nil)
		if err != nil {
			return err
		}
		_, err = Copy(t.Context(), src, "", &fakePlace{max: 1 << 20, files: map[string]string{}, fail: fail}, want, nil, nil, 1<<20, t.TempDir(), nil)
		return err
	}
	good := archive(t, entry{name: "a", body: noise(200 << 10)})
	down := errors.New("node down")
	for name, c := range map[string]struct {
		raw  []byte
		fail error
		want string
	}{
		"too big for the node": {archive(t, entry{name: "a", body: noise(2 << 20)}), nil, "trop gros"},
		"cut halfway":          {good[:len(good)/2], nil, ""},
		"checksum missing":     {good[:len(good)-4], nil, ""},
		"outside":              {archive(t, entry{name: "../../etc/passwd", body: "x"}), nil, "chemin refusé"},
		"not an archive":       {[]byte("<html>"), nil, "illisible"},
		"target down":          {good, down, "node down"},
	} {
		if err := run(c.raw, c.fail); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCheck(t *testing.T) {
	src := core.PlaceState{Power: "running", Snapshots: 1, DiskUsed: 100 << 20}
	dst := core.PlaceState{Power: "offline", Snapshots: 2, DiskTotal: 300 << 20, MaxPiece: 100 << 20}
	if err := Check(src, dst, false, false); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(s, d *core.PlaceState){
		"target on":           func(_, d *core.PlaceState) { d.Power = "running" },
		"source busy":         func(s, _ *core.PlaceState) { s.Busy = true },
		"no backup at source": func(s, _ *core.PlaceState) { s.Snapshots = 0 },
		"one at target":       func(_, d *core.PlaceState) { d.Snapshots = 1 },
		"too small":           func(s, _ *core.PlaceState) { s.DiskUsed = 250 << 20 },
	} {
		s, d := src, dst
		change(&s, &d)
		if Check(s, d, false, false) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	src.Snapshots, dst.Snapshots = 0, 1
	if err := Check(src, dst, true, true); err != nil {
		t.Errorf("resumed: %v", err)
	}
	want := Contents{"a": {"1", 150 << 20}, "b": {"2", 1}}
	if err := Room(want, Contents{"a": {"0", 90 << 20}, "mine": {"3", 10 << 20}}, dst); err != nil {
		t.Errorf("room: %v", err)
	}
	if Room(want, Contents{"mine": {"3", 90 << 20}}, dst) == nil {
		t.Error("no room, accepted")
	}
}
