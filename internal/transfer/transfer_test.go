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
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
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

// A file bigger than what is usually sent at once goes alone, up to what the
// node takes; the others still share small pieces.
func TestBigFile(t *testing.T) {
	big := noise(3 << 20)
	list := []entry{{name: "a", body: noise(600 << 10)}, {name: "b", body: noise(600 << 10)}, {name: "big", body: big}, {name: "c", body: "c"}}
	run := func(limit int64) (*fakePlace, error) {
		src := &fakePlace{snap: archive(t, list...)}
		dst := &fakePlace{max: limit, files: map[string]string{}}
		p := newPacker(dst, limit, t.TempDir())
		p.max = 1 << 20
		defer p.drop()
		err := walk(t.Context(), src, "", func(name string, h *tar.Header, r io.Reader) error { return p.add(t.Context(), name, h, r, h.Size) })
		if err == nil {
			err = p.flush(t.Context())
		}
		return dst, err
	}
	for _, limit := range []int64{0, 4 << 20} {
		dst, err := run(limit)
		if err != nil || len(dst.pieces) != 4 || dst.files["big"] != big {
			t.Errorf("limit %d: %v, pieces %v", limit, err, dst.pieces)
		}
	}
	if _, err := run(2 << 20); err == nil || !strings.Contains(err.Error(), "limite d'envoi 2 Mo") {
		t.Errorf("more than the node takes: %v", err)
	}
}

// shaky fails so many times before it takes a piece, having read some of it.
type shaky struct {
	*fakePlace
	left int
	err  error
}

func (p *shaky) Unpack(ctx context.Context, size int64, r io.Reader) error {
	if p.left > 0 {
		p.left--
		_, _ = io.CopyN(io.Discard, r, size/2)
		return p.err
	}
	return p.fakePlace.Unpack(ctx, size, r)
}

func TestPieceSentAgain(t *testing.T) {
	defer func(d time.Duration) { retryWait = d }(retryWait)
	retryWait = time.Millisecond
	src := &fakePlace{snap: archive(t, entry{name: "a", body: noise(100 << 10)})}
	want, err := Read(t.Context(), src, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	gone := &httpx.StatusError{Code: 502}
	for name, c := range map[string]struct {
		left int
		err  error
		ok   bool
	}{
		"cut twice":   {2, fmt.Errorf("upload: %w", io.ErrUnexpectedEOF), true},
		"node away":   {1, gone, true},
		"never":       {3, gone, false},
		"refused":     {1, &httpx.StatusError{Code: 403}, false},
		"panel error": {1, &httpx.StatusError{Code: 500}, false},
	} {
		dst := &shaky{&fakePlace{files: map[string]string{}}, c.left, c.err}
		if _, err := Copy(t.Context(), src, "", dst, want, nil, nil, 0, t.TempDir(), nil); (err == nil) != c.ok || c.ok && len(dst.files) != 1 {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestStale(t *testing.T) {
	f := File{"x", 1}
	want := Contents{"world/region/r.0.0.mca": f, "server.properties": f, "plugins/a.jar": f, "swap": f}
	have := Contents{
		"world/region/r.0.0.mca": f, "world/region/r.1.1.mca": f, "world/region/old/deep/x": f, "world_nether/a/b": f, "world_nether/c": f,
		"plugins/b.jar": f, "logs/1.log": f, "logs/archive/2": f, "eula.txt": f, "keep/me/not": f, "keep/me/log.txt": f, "swap/inside": f,
	}
	paths, n := Stale(want, have, Skip{"logs", "keep/me/log.txt"})
	exp := []string{"eula.txt", "keep/me/not", "plugins/b.jar", "swap", "world/region/old", "world/region/r.1.1.mca", "world_nether"}
	if !slices.Equal(paths, exp) || n != 8 {
		t.Errorf("%d: %q", n, paths)
	}
	if len(have) != 4 {
		t.Errorf("left: %v", have)
	}
	if paths, n := Stale(want, Contents{"plugins/a.jar": f}, nil); len(paths) != 0 || n != 0 {
		t.Errorf("nothing is old: %q", paths)
	}
}

type remover struct {
	got  []string
	fail []error
}

func (r *remover) RemovePaths(_ context.Context, paths []string) error {
	if len(r.fail) > 0 {
		err := r.fail[0]
		r.fail = r.fail[1:]
		return err
	}
	if len(paths) > clearBatch {
		return errors.New("too many at once")
	}
	r.got = append(r.got, paths...)
	return nil
}

func TestClear(t *testing.T) {
	defer func(d time.Duration) { retryWait = d }(retryWait)
	retryWait = time.Millisecond
	paths := make([]string, 450)
	for i := range paths {
		paths[i] = fmt.Sprint("f", i)
	}
	r := &remover{fail: []error{&httpx.StatusError{Code: 504}}}
	if err := Clear(t.Context(), r, paths); err != nil || !slices.Equal(r.got, paths) {
		t.Errorf("%v, %d deleted", err, len(r.got))
	}
	if err := Clear(t.Context(), &remover{fail: []error{&httpx.StatusError{Code: 403}}}, paths); err == nil {
		t.Error("a refusal is not told")
	}
}

// What Pelican writes about a server in its backups is not a file of it.
func TestWalkLeavesPelicanNoteOut(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range []struct{ name, owner, body string }{
		{".pelicanconfig", "pelican:prelude", "settings"}, {".pelicanconfig", "pelican", "own"}, {"sub/.pelicanconfig", "pelican:prelude", "other"},
	} {
		tw.WriteHeader(&tar.Header{Name: f.name, Typeflag: tar.TypeReg, Mode: 0o600, Size: int64(len(f.body)), Uname: f.owner, Gname: f.owner})
		io.WriteString(tw, f.body)
	}
	tw.Close()
	gz.Close()
	got := map[string]string{}
	err := walk(t.Context(), &fakePlace{snap: buf.Bytes()}, "1", func(name string, _ *tar.Header, r io.Reader) error {
		b, err := io.ReadAll(r)
		got[name] = string(b)
		return err
	})
	if err != nil || len(got) != 2 || got[".pelicanconfig"] != "own" || got["sub/.pelicanconfig"] != "other" {
		t.Errorf("%v, %v", got, err)
	}
}

// A second name of a file has no bytes of its own in an archive: it must
// arrive with those of the first one.
func TestCopyHardLinks(t *testing.T) {
	body := noise(200 << 10)
	raw := archive(t, entry{name: "./srv/a", body: body}, entry{name: "srv/b", link: "./srv/a", typ: tar.TypeLink}, entry{name: "srv/c", link: "srv/b", typ: tar.TypeLink},
		entry{name: "srv/one", body: "1"}, entry{name: "srv/two", link: "srv/one", typ: tar.TypeLink}, entry{name: "srv/s", link: "a", typ: tar.TypeSymlink}, entry{name: "srv/s2", link: "srv/s", typ: tar.TypeLink})
	want := map[string]string{"a": body, "b": body, "c": body, "one": "1", "two": "1", "s": "a", "s2": "a"}
	srv := serve(t, &raw)
	got, err := copied(t, NewArchive(srv.URL+"/whole", "srv", nil))
	if err != nil || !maps.Equal(got, want) {
		t.Errorf("%v: %d files", err, len(got))
	}
	src := &fakePlace{snap: raw}
	all, err := Read(t.Context(), src, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	dst := &fakePlace{files: map[string]string{}}
	did, err := Copy(t.Context(), src, "", dst, all, Contents{"srv/b": all["srv/b"]}, nil, 0, t.TempDir(), nil)
	if err != nil || did.Sent != 6 || did.Same != 1 || did.Skipped != 0 || dst.files["srv/c"] != body || dst.files["srv/b"] != "" {
		t.Errorf("%v: %+v", err, did)
	}
	src.snap = archive(t, entry{name: "b", link: "a", typ: tar.TypeLink})
	if _, err := Read(t.Context(), src, "", nil); err == nil {
		t.Error("a link to nothing is accepted")
	}
}
