// Package localdir lists backup files in a local or mounted folder: a
// network share, an SFTP or rclone mount (Google Drive, OneDrive, Dropbox,
// SFTP...), an NFS export. Read-only: a file is only opened to put a server
// back from it.
package localdir

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// MaxFiles bounds one listing.
const MaxFiles = 50000

// maxDepth bounds the walk below the root folder.
const maxDepth = 6

type Adapter struct {
	name, root, link string
	maxAge           time.Duration
	fsys             fs.FS
}

func New(name, root, link string, maxAge time.Duration) *Adapter {
	return &Adapter{name: name, root: root, link: link, maxAge: maxAge, fsys: os.DirFS(root)}
}

func (a *Adapter) Name() string            { return a.name }
func (a *Adapter) System() string          { return "dir" }
func (a *Adapter) Kind() core.Kind         { return core.KindBackup }
func (a *Adapter) MaxAge() time.Duration   { return a.maxAge }
func (a *Adapter) WithFS(f fs.FS) *Adapter { a.fsys = f; return a }

func (a *Adapter) Collect(ctx context.Context) (*core.Partial, error) {
	if a.root != "" {
		st, err := os.Stat(a.root)
		if err != nil {
			return nil, fmt.Errorf("folder %s: %w", a.root, err)
		}
		if !st.IsDir() {
			return nil, fmt.Errorf("%s is not a folder", a.root)
		}
	}
	p := &core.Partial{}
	errFull := errors.New("full")
	err := fs.WalkDir(a.fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			if name == "." {
				return err
			}
			return nil // unreadable sub-folder: skip it, keep the rest
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			if name != "." && (strings.HasPrefix(d.Name(), ".") || strings.Count(name, "/") >= maxDepth) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".") {
			return nil // links, devices and hidden files are not backups
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if len(p.Backups) >= MaxFiles {
			return errFull
		}
		loc := path.Dir(name)
		if loc == "." {
			loc = ""
		}
		p.Backups = append(p.Backups, core.Backup{
			Ref:       core.SourceRef{System: "dir", Instance: a.name, ID: name},
			Name:      d.Name(),
			Location:  filepath.ToSlash(loc),
			Size:      info.Size(),
			CreatedAt: info.ModTime().UTC(),
			Status:    core.BackupOK,
			Hint:      core.GuessHint(name, a.link),
		})
		return nil
	})
	if err != nil && !errors.Is(err, errFull) {
		return nil, fmt.Errorf("folder %s: %w", a.root, err)
	}
	if errors.Is(err, errFull) {
		return nil, fmt.Errorf("folder %s: more than %d files, point path at the backup folder itself", a.root, MaxFiles)
	}
	return p, nil
}

// OpenBackup never leaves the folder, even by a link.
func (a *Adapter) OpenBackup(_ context.Context, id string, from, to int64) (core.BackupPart, error) {
	var none core.BackupPart
	root, err := os.OpenRoot(a.root)
	if err != nil {
		return none, err
	}
	defer root.Close()
	// A pipe would wait for ever once opened.
	st, err := root.Lstat(filepath.FromSlash(id))
	if errors.Is(err, fs.ErrNotExist) {
		return none, core.ErrBackupGone
	}
	if err == nil && !st.Mode().IsRegular() {
		err = fmt.Errorf("%s: not a plain file", id)
	}
	if err != nil {
		return none, err
	}
	f, err := root.Open(filepath.FromSlash(id))
	if err != nil {
		return none, err
	}
	st, err = f.Stat()
	if err == nil {
		_, err = f.Seek(from, io.SeekStart)
	}
	if err != nil {
		f.Close()
		return none, err
	}
	var r io.Reader = f
	if to > 0 {
		r = io.LimitReader(f, to-from)
	}
	return core.BackupPart{Body: struct {
		io.Reader
		io.Closer
	}{r, f}, Size: st.Size(), Mark: fmt.Sprintf("%d %d", st.Size(), st.ModTime().UnixNano())}, nil
}
