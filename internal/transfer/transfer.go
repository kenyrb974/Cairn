// Package transfer copies the files of a server over those of another one.
// It only reads the source. The files go through Cairn, so that the two
// servers may be on machines or panels that do not know each other.
package transfer

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
)

// maxFiles bounds what is kept in memory: one line per file.
const maxFiles = 2_000_000

// Problems a person can solve.
var (
	ErrRunning = errors.New("le serveur de destination doit être arrêté : arrête-le sur son panel")
	ErrBusy    = errors.New("un des deux serveurs est suspendu, en installation ou en restauration")
)

// Need is how many snapshots each side must still accept.
const (
	NeedSource = 1
	NeedTarget = 2 // to go back, then to check
)

// Check refuses what cannot work, before anything is made. have: the
// snapshots an earlier try already made on each side.
func Check(src, dst core.PlaceState, haveSource, haveTarget bool) error {
	left := func(st core.PlaceState, need int, have bool) bool {
		if have {
			need--
		}
		return st.Snapshots >= need
	}
	switch {
	case src.Busy || dst.Busy:
		return ErrBusy
	case dst.Power != "offline":
		return ErrRunning
	case !left(src, NeedSource, haveSource):
		return errors.New("le serveur de départ n'a plus de place pour une sauvegarde : augmente sa limite de sauvegardes ou supprimes-en une")
	case !left(dst, NeedTarget, haveTarget):
		return fmt.Errorf("le serveur de destination doit pouvoir garder %d sauvegardes de plus : augmente sa limite ou supprimes-en", NeedTarget)
	}
	return room(src.DiskUsed, dst) // what the panel last saw: Room knows better later
}

// Room says whether the target can hold the files of the source, on top of
// its own that stay.
func Room(want, have Contents, dst core.PlaceState) error {
	total := int64(0)
	for _, f := range want {
		total += f.Size
	}
	for name, f := range have {
		if _, ok := want[name]; !ok {
			total += f.Size
		}
	}
	return room(total, dst)
}

func room(total int64, dst core.PlaceState) error {
	if dst.DiskTotal > 0 && total+dst.MaxPiece > dst.DiskTotal {
		return fmt.Errorf("place insuffisante sur le serveur de destination : il faut %s, plus %s pour travailler, et sa limite est de %s", Size(total), Size(dst.MaxPiece), Size(dst.DiskTotal))
	}
	return nil
}

// Size is for a person.
func Size(n int64) string {
	switch {
	case n < 1<<20:
		return fmt.Sprintf("%d Ko", (n+1023)>>10)
	case n < 10<<30:
		return fmt.Sprintf("%d Mo", (n+1<<20-1)>>20)
	}
	return fmt.Sprintf("%d Go", n>>30)
}

// walk reads every entry of a snapshot. The end of the archive is checked:
// a copy cut halfway is an error, not a short list.
func walk(ctx context.Context, p core.Source, id string, fn func(name string, h *tar.Header, r io.Reader) error) error {
	body, err := p.OpenSnapshot(ctx, id)
	if err != nil {
		return err
	}
	defer body.Close()
	zr, err := gzip.NewReader(body)
	if err != nil {
		return fmt.Errorf("sauvegarde illisible : %w", err)
	}
	tr := tar.NewReader(zr)
	for n := 0; ; n++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("sauvegarde illisible : %w", err)
		}
		if n >= maxFiles {
			return fmt.Errorf("plus de %d fichiers", maxFiles)
		}
		name := path.Clean(strings.TrimLeft(h.Name, "/"))
		if name == "." {
			continue
		}
		if strings.HasPrefix(name, "../") || name == ".." {
			return fmt.Errorf("chemin refusé dans la sauvegarde : %q", h.Name)
		}
		if err := fn(name, h, tr); err != nil {
			return err
		}
	}
	if _, err := io.Copy(io.Discard, zr); err != nil { // up to its checksum
		return fmt.Errorf("sauvegarde incomplète : %w", err)
	}
	return nil
}

// Contents is every file and link of a server, by path.
type Contents map[string]File

// File is what tells a file from another one.
type File struct {
	Print string
	Size  int64
}

// Bytes is the size of all the files.
func (c Contents) Bytes() (n int64) {
	for _, f := range c {
		n += f.Size
	}
	return n
}

func link(h *tar.Header) File     { return File{Print: "link " + h.Linkname} }
func isFile(h *tar.Header) bool   { return h.Typeflag == tar.TypeReg }
func isLink(h *tar.Header) bool   { return h.Typeflag == tar.TypeSymlink }
func isFolder(h *tar.Header) bool { return h.Typeflag == tar.TypeDir }

// Read gives the contents of a snapshot.
func Read(ctx context.Context, p core.Source, id string, progress func(bytes int64)) (Contents, error) {
	out, total := Contents{}, int64(0)
	err := walk(ctx, p, id, func(name string, h *tar.Header, r io.Reader) error {
		switch {
		case isLink(h):
			out[name] = link(h)
		case isFile(h):
			sum := sha256.New()
			n, err := io.Copy(sum, r)
			if err != nil {
				return err
			}
			out[name] = File{string(sum.Sum(nil)), n}
			if total += n; progress != nil {
				progress(total)
			}
		}
		return nil
	})
	return out, err
}

// Copied is what Copy did.
type Copied struct {
	Sent, Same int // files
	Bytes      int64
	Skipped    int // sockets, devices: a server has no use for them
}

// Copy sends the files of the snapshot id of src, whose contents are want,
// that dst does not already have. A file goes whole: running it again is
// harmless. skip is what want was taken without.
func Copy(ctx context.Context, src core.Source, id string, dst core.Place, want, have Contents, skip Skip, maxPiece int64, tmp string, progress func(bytes int64)) (Copied, error) {
	var done Copied
	p := &packer{dst: dst, max: maxPiece, dir: tmp}
	defer p.drop()
	var read int64
	err := walk(ctx, src, id, func(name string, h *tar.Header, r io.Reader) error {
		switch {
		case skip.Has(name):
			return nil
		case isFolder(h):
			return p.add(ctx, name, h, nil, 0)
		case !isLink(h) && !isFile(h):
			done.Skipped++
			return nil
		}
		f := want[name]
		if read += f.Size; progress != nil {
			defer progress(read)
		}
		if had, ok := have[name]; ok && had == f {
			done.Same++
			return nil
		}
		done.Sent++
		if isLink(h) {
			return p.add(ctx, name, h, nil, 0)
		}
		done.Bytes += h.Size
		return p.add(ctx, name, h, r, h.Size)
	})
	if err == nil {
		err = p.flush(ctx)
	}
	return done, err
}

// packer fills pieces small enough for the target.
type packer struct {
	dst   core.Place
	max   int64
	dir   string
	f     *os.File
	gz    *gzip.Writer
	tw    *tar.Writer
	files int
	plain int64 // bytes put in, not compressed
}

// overhead: what tar and gzip may add to a file, at most.
func overhead(n int64) int64 { return 64<<10 + n>>10 }

func (p *packer) add(ctx context.Context, name string, h *tar.Header, r io.Reader, n int64) error {
	// Compression only helps: what goes in is counted as it is, unless the
	// file is alone in its piece.
	if p.max > 0 && p.files > 0 && p.plain+n+overhead(p.plain+n) > p.max {
		if err := p.flush(ctx); err != nil {
			return err
		}
	}
	if p.f == nil {
		f, err := os.CreateTemp(p.dir, "cairn-piece-*")
		if err != nil {
			return err
		}
		_ = os.Remove(f.Name()) // where the system allows it, so that a crash leaves nothing
		p.f, p.gz = f, gzip.NewWriter(f)
		p.tw = tar.NewWriter(p.gz)
	}
	out := tar.Header{Typeflag: h.Typeflag, Name: name, Linkname: h.Linkname, Mode: h.Mode & 0o777, Size: n, ModTime: h.ModTime, Format: tar.FormatPAX}
	if isFolder(h) {
		out.Name += "/"
	}
	if err := p.tw.WriteHeader(&out); err != nil {
		return err
	}
	if r != nil {
		if _, err := io.Copy(p.tw, r); err != nil {
			return err
		}
	}
	p.files++
	p.plain += n + 1024 // its header and its padding
	if p.max > 0 && p.plain+overhead(p.plain) > p.max {
		if p.files == 1 {
			// Alone and big: only its real size counts.
			if err := p.close(); err != nil {
				return err
			}
			if st, err := p.f.Stat(); err != nil {
				return err
			} else if st.Size() > p.max {
				return fmt.Errorf("fichier trop gros pour le node de destination : %s (%s, limite d'envoi %s). Augmente la limite d'envoi du node", name, Size(n), Size(p.max))
			}
		}
		return p.flush(ctx)
	}
	return nil
}

func (p *packer) close() error {
	if p.tw == nil {
		return nil
	}
	err := errors.Join(p.tw.Close(), p.gz.Close())
	p.tw = nil
	return err
}

func (p *packer) flush(ctx context.Context) error {
	if p.f == nil {
		return nil
	}
	defer p.drop()
	if err := p.close(); err != nil {
		return err
	}
	n, err := p.f.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	if _, err := p.f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return p.dst.Unpack(ctx, n, p.f)
}

func (p *packer) drop() {
	if p.f != nil {
		p.f.Close()
		os.Remove(p.f.Name())
	}
	*p = packer{dst: p.dst, max: p.max, dir: p.dir}
}

// Diff compares what should be there with what is. extra files were there
// before, or were written since.
func Diff(want, got Contents) (wrong []string, extra int) {
	for name, sum := range want {
		if got[name] != sum {
			wrong = append(wrong, name)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			extra++
		}
	}
	slices.Sort(wrong)
	return wrong, extra
}
