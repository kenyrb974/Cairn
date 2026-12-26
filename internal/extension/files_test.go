package extension

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/transfer"
)

var filesPerms = []string{PermProvide, PermBackups, PermVault, PermFiles}

func (b *bench) disk(inv *core.Inventory, id string) core.Place {
	b.t.Helper()
	m, ok := b.sup.Files(probeID)
	if !ok {
		b.t.Fatal("no files")
	}
	for _, s := range inv.Servers {
		if s.Ref.ID == id {
			p, err := m.Place(b.t.Context(), s)
			if err != nil {
				b.t.Fatal(err)
			}
			return p
		}
	}
	b.t.Fatal("no server " + id)
	return nil
}

// read gives what a server holds now.
func (b *bench) read(p core.Place) (string, transfer.Contents) {
	b.t.Helper()
	id, err := p.Snapshot(b.t.Context(), "x")
	if err != nil {
		b.t.Fatal(err)
	}
	c, err := transfer.Read(b.t.Context(), p, id, nil)
	if err != nil {
		b.t.Fatal(err)
	}
	return id, c
}

func TestFilesCopyAndGoBack(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("files", perms(filesPerms...))
	inv, ctx := b.brings(), t.Context()
	src, dst := b.disk(inv, "201"), b.disk(inv, "202")

	st, err := dst.State(ctx)
	if err != nil || st.DiskTotal != 1<<30 || st.MaxPiece != 1<<20 || st.DiskUsed == 0 {
		t.Fatalf("%+v %v", st, err)
	}
	from, want := b.read(src)
	before, had := b.read(dst)
	if len(want) != 2 || want["world/level.dat"].Size != 1_600_000 {
		t.Fatalf("%+v", want)
	}
	done, err := transfer.Copy(ctx, src, from, dst, want, had, nil, st.MaxPiece, t.TempDir(), nil)
	if err != nil || done.Sent != 2 {
		t.Fatalf("%+v %v", done, err)
	}
	after, got := b.read(dst)
	if wrong, extra := transfer.Diff(want, got); len(wrong) > 0 || extra != 1 {
		t.Errorf("wrong %v, extra %d", wrong, extra)
	}

	if err := dst.RestoreSnapshot(ctx, before); err != nil {
		t.Fatal(err)
	}
	_, got = b.read(dst)
	if wrong, extra := transfer.Diff(had, got); len(wrong) > 0 || extra > 0 {
		t.Errorf("not as before: %v, %d more", wrong, extra)
	}
	if err := dst.DeleteSnapshot(ctx, after); err != nil {
		t.Error(err)
	}
	if ok, err := dst.HasSnapshot(ctx, after); ok || err != nil {
		t.Errorf("still there: %v %v", ok, err)
	}
}

func TestFilesFailures(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("files", perms(filesPerms...))
	inv, ctx := b.brings(), t.Context()
	var no *core.Refusal

	if _, err := b.disk(inv, "201").OpenSnapshot(ctx, "gone"); !errors.As(err, &no) {
		t.Errorf("no such backup: %v", err)
	}
	junk := bytes.Repeat([]byte("x"), 3<<20)
	if err := b.disk(inv, "203").Unpack(ctx, int64(len(junk)), bytes.NewReader(junk)); !errors.Is(err, core.ErrFailedThere) || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("a disk that refuses: %v", err)
	}
	// Half an archive must not pass for a whole one.
	dst := b.disk(inv, "202")
	if err := dst.Unpack(ctx, 100, strings.NewReader("short")); err == nil {
		t.Error("half an archive was taken")
	}
	// Cairn may stop reading in the middle, or run out of time.
	src := b.disk(inv, "201")
	id, _ := b.read(src)
	for range 3 {
		r, err := src.OpenSnapshot(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.Read(make([]byte, 10)); err != nil {
			t.Error(err)
		}
		r.Close()
	}
	short, cancel := context.WithCancel(ctx)
	r, err := src.OpenSnapshot(short, id)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := io.Copy(io.Discard, r); err == nil {
		t.Error("read after the end of its context")
	}
	r.Close()
	if _, got := b.read(src); len(got) != 2 {
		t.Errorf("it no longer works after that: %v", got)
	}

	if err := b.a.Disable(ctx, "keny", probeID); err != nil {
		t.Fatal(err)
	}
	b.waitState(probeID, StateDisabled)
	if _, ok := b.sup.Files(probeID); ok {
		t.Error("files of a stopped extension")
	}
	tctx, done := context.WithTimeout(ctx, 5*time.Second)
	defer done()
	if err := dst.Unpack(tctx, 1, strings.NewReader("x")); !errors.As(err, &no) {
		t.Errorf("once stopped: %v", err)
	}
}

func TestFilesNeedsPermission(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("files", perms(PermProvide, PermBackups, PermVault))
	b.brings()
	if _, ok := b.sup.Files(probeID); ok {
		t.Error("allowed without a permission")
	}
}
