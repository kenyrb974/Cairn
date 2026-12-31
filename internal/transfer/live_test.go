package transfer_test

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/adapters/pterodactyl"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/transfer"
)

// TestOnARealPanel copies a server over another one, then puts the target
// back. Only for a throwaway panel: CAIRN_TEST_PTERO_URL, _APP and _CLIENT
// (its two keys), _FROM and _TO (the numbers of the servers). _TYPE is
// "pelican" for a Pelican. With _PAGE, the address of a server page, the source
// is read as an outside customer.
func TestOnARealPanel(t *testing.T) {
	env := func(k string) string { return os.Getenv("CAIRN_TEST_PTERO_" + k) }
	if env("URL") == "" {
		t.Skip("CAIRN_TEST_PTERO_URL is not set")
	}
	ctx := t.Context()
	a, err := pterodactyl.New("eu", cmp.Or(env("TYPE"), "pterodactyl"), env("URL"), env("APP"), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.AllowPower(env("CLIENT"), ""); err != nil {
		t.Fatal(err)
	}
	place := func(id string) core.Place {
		srv, err := a.Server(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		p, err := a.Place(ctx, srv)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	said := func(what string) { // how long each part of a big copy takes
		t.Logf("%6s %s", time.Since(start).Round(time.Second), what)
		start = time.Now()
	}
	dst := place(env("TO"))
	var src core.Source
	if page, err := url.Parse(env("PAGE")); env("PAGE") == "" {
		src = place(env("FROM"))
	} else if panel, id, ok := pterodactyl.ServerPage(page); err == nil && ok {
		src = pterodactyl.Outside(panel, id, env("CLIENT"), http.DefaultTransport)
	} else {
		t.Fatalf("_PAGE is not the page of a server: %v", err)
	}
	from, err := src.State(ctx)
	must(err)
	to, err := dst.State(ctx)
	must(err)
	t.Logf("from %+v, to %+v", from, to)
	must(transfer.Check(from, to, false, false))
	copyOf, err := src.Snapshot(ctx, "cairn: test")
	must(err)
	defer src.DeleteSnapshot(ctx, copyOf)
	said("backup of the source")
	before, err := dst.Snapshot(ctx, "cairn: before")
	must(err)
	defer dst.DeleteSnapshot(ctx, before)
	have, err := transfer.Read(ctx, dst, before, nil)
	must(err)
	want, err := transfer.Read(ctx, src, copyOf, nil)
	must(err)
	must(transfer.Room(want, have, to))
	t.Logf("%d files, %s", len(want), transfer.Size(want.Bytes()))
	said("backup of the target, and both read")
	did, err := transfer.Copy(ctx, src, copyOf, dst, want, have, nil, to.MaxPiece, t.TempDir(), nil)
	must(err)
	t.Logf("%+v", did)
	said(fmt.Sprintf("copy %+v", did))
	after, err := dst.Snapshot(ctx, "cairn: check")
	must(err)
	got, err := transfer.Read(ctx, dst, after, nil)
	must(err)
	must(dst.DeleteSnapshot(ctx, after))
	said("backup of the target, and read")
	if wrong, extra := transfer.Diff(want, got); len(wrong) > 0 || len(want) == 0 {
		t.Fatalf("%d of %d files differ: %.20q, %d more", len(wrong), len(want), wrong, extra)
	}
	must(dst.RestoreSnapshot(ctx, before))
	said("put back")
	again, err := dst.Snapshot(ctx, "cairn: put back")
	must(err)
	defer dst.DeleteSnapshot(ctx, again)
	back, err := transfer.Read(ctx, dst, again, nil)
	must(err)
	if wrong, extra := transfer.Diff(have, back); len(wrong) > 0 || extra > 0 {
		t.Errorf("not put back: %.20q, %d more", wrong, extra)
	}
}

// TestExportOnARealPanel puts the databases of a server in one of its
// backups, then takes them away from its files. The server is _FROM, with
// databases Cairn can reach.
func TestExportOnARealPanel(t *testing.T) {
	env := func(k string) string { return os.Getenv("CAIRN_TEST_PTERO_" + k) }
	if env("EXPORT") == "" {
		t.Skip("CAIRN_TEST_PTERO_EXPORT is not set")
	}
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	a, err := pterodactyl.New("eu", "pterodactyl", env("URL"), env("APP"), "")
	must(err)
	must(a.AllowPower(env("CLIENT"), ""))
	srv, err := a.Server(ctx, env("FROM"))
	must(err)
	p, err := a.Place(ctx, srv)
	must(err)
	const folder = "cairn-bases-essai"
	read := func(name string) transfer.Contents {
		id, err := p.Snapshot(ctx, name)
		must(err)
		defer p.DeleteSnapshot(ctx, id)
		got, err := transfer.Read(ctx, p, id, nil)
		must(err)
		return got
	}
	before := read("cairn: before")
	want, done, err := transfer.Dump(ctx, p, transfer.NewLimiter(0), folder, t.TempDir(), nil)
	must(err)
	t.Logf("%+v", done)
	with := read("cairn: with databases")
	if len(want) == 0 || with.Under(folder).Fingerprint() != want.Fingerprint() {
		t.Errorf("%d files of databases written, %d in the archive", len(want), len(with.Under(folder)))
	}
	remover, ok := p.(core.FolderRemover)
	if !ok {
		t.Fatal("no way to take the folder away")
	}
	must(remover.RemoveFolder(ctx, folder))
	must(remover.RemoveFolder(ctx, folder)) // already gone
	after := read("cairn: after")
	if wrong, extra := transfer.Diff(before, after); len(wrong) > 0 || extra > 0 {
		t.Errorf("the server is not as before: %q, %d more", wrong, extra)
	}
}

// TestClearOnARealPanel removes from _TO what _FROM does not have, then puts it
// back.
func TestClearOnARealPanel(t *testing.T) {
	env := func(k string) string { return os.Getenv("CAIRN_TEST_PTERO_" + k) }
	if env("CLEAR") == "" {
		t.Skip("CAIRN_TEST_PTERO_CLEAR is not set")
	}
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	a, err := pterodactyl.New("eu", "pterodactyl", env("URL"), env("APP"), "")
	must(err)
	must(a.AllowPower(env("CLIENT"), ""))
	read := func(p core.Place) (string, transfer.Contents) {
		id, err := p.Snapshot(ctx, "cairn: clear")
		must(err)
		t.Cleanup(func() { _ = p.DeleteSnapshot(context.Background(), id) })
		got, err := transfer.Read(ctx, p, id, nil)
		must(err)
		return id, got
	}
	place := func(id string) core.Place {
		srv, err := a.Server(ctx, id)
		must(err)
		p, err := a.Place(ctx, srv)
		must(err)
		return p
	}
	src, dst := place(env("FROM")), place(env("TO"))
	st, err := dst.State(ctx)
	must(err)
	names, err := dst.(core.Lister).TopNames(ctx)
	must(err)
	t.Logf("%d bytes says the panel, at the root: %q", st.DiskUsed, names)
	_, want := read(src)
	before, have := read(dst)
	all := maps.Clone(have)
	paths, n := transfer.Stale(want, have, nil)
	t.Logf("%d files, by %d paths, the last: %q", n, len(paths), paths[max(0, len(paths)-6):])
	if n == 0 {
		t.Fatal("nothing to remove: the trial shows nothing")
	}
	must(transfer.Clear(ctx, dst.(core.PathRemover), paths))
	must(transfer.Clear(ctx, dst.(core.PathRemover), paths)) // as after a cut
	_, left := read(dst)
	if !maps.Equal(left, have) {
		t.Errorf("%d files left, %d expected", len(left), len(have))
	}
	must(dst.RestoreSnapshot(ctx, before))
	if _, back := read(dst); !maps.Equal(back, all) {
		t.Errorf("%d files put back, of %d", len(back), len(all))
	}
}
