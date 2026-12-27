package selfbackup

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Folder is where the backups are kept, and the only place where old ones
// are deleted.
type Folder struct {
	Dir string
	Now func() time.Time
	mu  sync.Mutex // one backup at a time
}

const (
	ext = ".cairnbak"
	// beforeTag marks the copy made before a restore: never deleted by Cairn.
	beforeTag = "-avant-restauration"
	partial   = ".partiel"
	stampFmt  = "20060102-150405"
)

var nameRe = regexp.MustCompile(`^cairn-(\d{8}-\d{6})(` + beforeTag + `)?\.cairnbak$`)

// Info is one backup of the folder.
type Info struct {
	Name   string
	At     time.Time
	Size   int64
	Before bool // made before a restore
}

var ErrBusy = errors.New("une sauvegarde de Cairn est déjà en cours")

// ErrFolder wraps what the system says about the folder.
var ErrFolder = errors.New("Cairn ne peut pas écrire dans le dossier de ses sauvegardes")

func (f *Folder) now() time.Time {
	if f.Now != nil {
		return f.Now().UTC()
	}
	return time.Now().UTC()
}

// Create writes a backup, reads it back whole, then gives it its name: a
// file with the name of a backup is always a complete one.
func (f *Folder) Create(ctx context.Context, to Recipient, c Content) (Info, *Summary, error) {
	b, sum, _, err := f.create(ctx, to, c, "")
	return b, sum, err
}

// create also returns the key of this file, which nothing keeps.
func (f *Folder) create(ctx context.Context, to Recipient, c Content, tag string) (Info, *Summary, []byte, error) {
	if !f.mu.TryLock() {
		return Info{}, nil, nil, ErrBusy
	}
	defer f.mu.Unlock()
	_, missing := os.Stat(f.Dir)
	err := os.MkdirAll(f.Dir, 0o700)
	if err == nil && missing != nil {
		err = ownLike(f.Dir, filepath.Dir(f.Dir))
	}
	if err != nil {
		return Info{}, nil, nil, fmt.Errorf("%w : %w", ErrFolder, err)
	}
	now := f.now()
	f.sweep(now)
	var name, final string
	for try := 0; ; try++ {
		name = "cairn-" + now.Format(stampFmt) + tag + ext
		final = filepath.Join(f.Dir, name)
		if _, err := os.Lstat(final); err != nil {
			break
		}
		// One was made in this very second, and names go by the second.
		if try == 3 {
			return Info{}, nil, nil, ErrBusy
		}
		select {
		case <-ctx.Done():
			return Info{}, nil, nil, ctx.Err()
		case <-time.After(now.Truncate(time.Second).Add(time.Second).Sub(now)):
		}
		now = f.now()
	}
	tmp, err := os.OpenFile(final+partial, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return Info{}, nil, nil, fmt.Errorf("%w : %w", ErrFolder, err)
	}
	defer os.Remove(tmp.Name()) // renamed by then, unless something failed
	defer tmp.Close()
	bw := bufio.NewWriterSize(tmp, 1<<20)
	sw, key, err := seal(bw, to, now)
	if err != nil {
		return Info{}, nil, nil, err
	}
	wrote, err := write(ctx, sw, c, now)
	if err == nil {
		err = sw.Close()
	}
	if err == nil {
		err = bw.Flush()
	}
	if err == nil {
		err = tmp.Sync()
	}
	if err != nil {
		return Info{}, nil, nil, err
	}
	n := len(wrote.Manifest.Collections)
	c.progress(n, n)
	size, err := tmp.Seek(0, 1)
	if err != nil {
		return Info{}, nil, nil, err
	}
	if _, err := tmp.Seek(0, 0); err != nil {
		return Info{}, nil, nil, err
	}
	clear, err := unseal(tmp, "", key)
	if err != nil {
		return Info{}, nil, nil, fmt.Errorf("relecture : %w", err)
	}
	sum, err := read(ctx, clear, visitor{})
	if err == nil && sum.Total() != wrote.Total() {
		err = ErrDamaged
	}
	if err != nil {
		return Info{}, nil, nil, fmt.Errorf("relecture : %w", err)
	}
	if err := tmp.Close(); err != nil {
		return Info{}, nil, nil, err
	}
	// Made by root, it must still be readable by the account of Cairn.
	if err := ownLike(tmp.Name(), f.Dir); err != nil {
		return Info{}, nil, nil, err
	}
	if err := os.Rename(tmp.Name(), final); err != nil {
		return Info{}, nil, nil, fmt.Errorf("%w : %w", ErrFolder, err)
	}
	return Info{Name: name, At: now.Truncate(time.Second), Size: size, Before: tag != ""}, sum, key, nil
}

// sweep removes what a brutal stop left half-written.
func (f *Folder) sweep(now time.Time) {
	list, _ := os.ReadDir(f.Dir)
	for _, e := range list {
		base, ok := strings.CutSuffix(e.Name(), partial)
		if info, err := e.Info(); ok && nameRe.MatchString(base) && err == nil && now.Sub(info.ModTime()) > 24*time.Hour {
			_ = os.Remove(filepath.Join(f.Dir, e.Name()))
		}
	}
}

// List returns the backups, newest first. A folder that does not exist yet
// is empty.
func (f *Folder) List() ([]Info, error) {
	list, err := os.ReadDir(f.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Info
	for _, e := range list {
		m := nameRe.FindStringSubmatch(e.Name())
		if m == nil || !e.Type().IsRegular() {
			continue
		}
		at, err := time.Parse(stampFmt, m[1])
		info, ierr := e.Info()
		if err != nil || ierr != nil {
			continue
		}
		out = append(out, Info{Name: e.Name(), At: at, Size: info.Size(), Before: m[2] != ""})
	}
	slices.SortFunc(out, func(a, b Info) int { return strings.Compare(b.Name, a.Name) })
	return out, nil
}

// Open opens one of List.
func (f *Folder) Open(name string) (*os.File, Info, error) {
	list, err := f.List()
	if err != nil {
		return nil, Info{}, err
	}
	i := slices.IndexFunc(list, func(x Info) bool { return x.Name == name })
	if i < 0 {
		return nil, Info{}, fs.ErrNotExist
	}
	file, err := os.Open(filepath.Join(f.Dir, name))
	return file, list[i], err
}

// Prune deletes the oldest backups beyond keep. Copies made before a
// restore do not count and stay.
func (f *Folder) Prune(keep int) (int, error) {
	if keep < 1 {
		return 0, nil
	}
	list, err := f.List()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, b := range list {
		if b.Before {
			continue
		}
		if keep--; keep >= 0 {
			continue
		}
		if err := os.Remove(filepath.Join(f.Dir, b.Name)); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// Verify reads a whole backup with its password and writes nothing.
func Verify(ctx context.Context, file string, password string) (*Summary, error) {
	r, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return walk(ctx, r, password, visitor{})
}

func walk(ctx context.Context, f *os.File, password string, v visitor) (*Summary, error) {
	if _, err := f.Seek(0, 0); err != nil {
		return nil, err
	}
	clear, err := unseal(f, password, nil)
	if err != nil {
		return nil, err
	}
	return read(ctx, clear, v)
}
