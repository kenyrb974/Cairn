package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/sdk"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// diskSystem is a system whose servers are folders in memory.
type diskSystem struct {
	sync.Mutex
	files map[string]map[string][]byte // by server, then path
	kept  map[string]map[string][]byte // by backup
	of    map[string]string            // the server of a backup
	made  int
}

var disks = &diskSystem{
	files: map[string]map[string][]byte{
		"201": {"server.properties": []byte("motd=hello\n"), "world/level.dat": bytes.Repeat([]byte("0123456789abcdef"), 100_000)},
		"202": {"old.txt": []byte("before"), "server.properties": []byte("motd=other\n")},
		"203": {}, // refuses to be written
	},
	kept: map[string]map[string][]byte{}, of: map[string]string{},
}

func (d *diskSystem) list() *protocol.Collected {
	d.Lock()
	defer d.Unlock()
	c := &protocol.Collected{}
	for _, id := range slices.Sorted(maps.Keys(d.files)) {
		c.Servers = append(c.Servers, protocol.CollectedServer{ID: id, Name: "disk " + id})
	}
	for _, id := range slices.Sorted(maps.Keys(d.kept)) {
		c.Backups = append(c.Backups, protocol.CollectedBackup{ID: id, Name: id, Status: "ok", CreatedAt: time.Now().Add(-time.Second), ServerID: d.of[id]})
	}
	return c
}

func (d *diskSystem) state(_ context.Context, _ *sdk.Cairn, server string) (*protocol.ServerState, error) {
	d.Lock()
	defer d.Unlock()
	st := &protocol.ServerState{Power: "offline", DiskTotal: 1 << 30, MaxUpload: 1 << 20}
	for _, b := range d.files[server] {
		st.DiskUsed += int64(len(b))
	}
	for id, of := range d.of {
		if of == server {
			st.Backups = append(st.Backups, id)
		}
	}
	return st, nil
}

func (d *diskSystem) backup(_ context.Context, _ *sdk.Cairn, server, _ string) (string, error) {
	d.Lock()
	defer d.Unlock()
	d.made++
	id := fmt.Sprintf("s%d", d.made)
	d.kept[id], d.of[id] = maps.Clone(d.files[server]), server
	return id, nil
}

func (d *diskSystem) restore(_ context.Context, _ *sdk.Cairn, server, backup string) error {
	d.Lock()
	defer d.Unlock()
	d.files[server] = maps.Clone(d.kept[backup])
	return nil
}

func (d *diskSystem) remove(_ context.Context, _ *sdk.Cairn, _, backup string) error {
	d.Lock()
	defer d.Unlock()
	delete(d.kept, backup)
	delete(d.of, backup)
	return nil
}

func (d *diskSystem) open(ctx context.Context, _ *sdk.Cairn, server, backup string) (io.ReadCloser, error) {
	d.Lock()
	files := d.kept[backup]
	d.Unlock()
	if files == nil {
		return nil, sdk.Refused("no such backup")
	}
	pr, pw := io.Pipe()
	context.AfterFunc(ctx, func() { pw.CloseWithError(ctx.Err()) })
	go func() {
		gz := gzip.NewWriter(pw)
		tw := tar.NewWriter(gz)
		for _, name := range slices.Sorted(maps.Keys(files)) {
			_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o644, Size: int64(len(files[name]))})
			_, _ = tw.Write(files[name])
		}
		pw.CloseWithError(errors.Join(tw.Close(), gz.Close()))
	}()
	return pr, nil
}

func (d *diskSystem) unpack(_ context.Context, _ *sdk.Cairn, server string, _ int64, r io.Reader) error {
	if server == "203" {
		return errors.New("disk is read-only")
	}
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	got := map[string][]byte{}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break // without reading the end of the archive
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		if !filepath.IsLocal(strings.TrimPrefix(h.Name, "./")) {
			return sdk.Refused("path %q", h.Name)
		}
		if got[strings.TrimPrefix(h.Name, "./")], err = io.ReadAll(tr); err != nil {
			return err
		}
	}
	d.Lock()
	defer d.Unlock()
	maps.Copy(d.files[server], got)
	return nil
}

func diskConnector() sdk.Connector {
	return sdk.Connector{State: disks.state, Backup: disks.backup, Restore: disks.restore, DeleteBackup: disks.remove,
		OpenBackup: disks.open, Unpack: disks.unpack}
}
