// Package transfer copies the files of a server over those of another one.
// It only reads the source. The files go through Cairn, so that the two
// servers may be on machines or panels that do not know each other.
package transfer

import (
	"archive/tar"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// UsualPiece is what is sent at once, when the node takes more: a cut costs one
// piece. Only a file that is bigger goes in one of its own size.
const UsualPiece = 512 << 20

// retryWait is the pause before a piece is sent again.
var retryWait = 5 * time.Second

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
		name := entryName(h.Name)
		if name == "." {
			continue
		}
		if strings.HasPrefix(name, "../") || name == ".." {
			return fmt.Errorf("chemin refusé dans la sauvegarde : %q", h.Name)
		}
		if panelNote(name, h) {
			continue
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

func entryName(s string) string { return path.Clean(strings.TrimLeft(s, "/")) }

// panelNote: Pelican puts the settings of the server (its name, ports and
// variables) first in a backup, as a file the server does not have. They
// belong to the server of departure alone. The owner cannot be the one of a
// real file (Wings of Pelican 1.0, server/filesystem/archive.go).
func panelNote(name string, h *tar.Header) bool {
	const owner = "pelican:prelude"
	return name == ".pelicanconfig" && isFile(h) && h.Uname == owner && h.Gname == owner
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
func isFile(h *tar.Header) bool   { return h.Typeflag == tar.TypeReg || h.Typeflag == tar.TypeGNUSparse }
func isLink(h *tar.Header) bool   { return h.Typeflag == tar.TypeSymlink }
func isTwin(h *tar.Header) bool   { return h.Typeflag == tar.TypeLink } // a hard link: a second name of a file already read
func isFolder(h *tar.Header) bool { return h.Typeflag == tar.TypeDir }

// Read gives the contents of a snapshot.
func Read(ctx context.Context, p core.Source, id string, progress func(bytes int64)) (Contents, error) {
	out, total := Contents{}, int64(0)
	err := walk(ctx, p, id, func(name string, h *tar.Header, r io.Reader) error {
		switch {
		case isLink(h):
			out[name] = link(h)
		case isTwin(h):
			f, ok := out[entryName(h.Linkname)]
			if !ok {
				return fmt.Errorf("%s est un lien vers %s, que la sauvegarde ne contient pas avant lui", name, h.Linkname)
			}
			out[name] = f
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
// harmless. skip is what want was taken without. maxPiece: the most the node
// takes at once, 0 for no limit.
func Copy(ctx context.Context, src core.Source, id string, dst core.Place, want, have Contents, skip Skip, maxPiece int64, tmp string, progress func(bytes int64)) (Copied, error) {
	var done Copied
	p := newPacker(dst, maxPiece, tmp)
	defer p.drop()
	var read int64
	first, twins := map[string]string{}, map[string][]string{} // hard links, by the file that has the bytes
	err := walk(ctx, src, id, func(name string, h *tar.Header, r io.Reader) error {
		if isTwin(h) { // maybe of another one
			first[name] = cmp.Or(first[entryName(h.Linkname)], entryName(h.Linkname))
		}
		switch {
		case skip.Has(name):
			return nil
		case isFolder(h):
			return p.add(ctx, name, h, nil, 0)
		case !isLink(h) && !isFile(h) && !isTwin(h):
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
		if isTwin(h) { // its bytes are behind us
			twins[first[name]] = append(twins[first[name]], name)
			return nil
		}
		if isLink(h) {
			return p.add(ctx, name, h, nil, 0)
		}
		done.Bytes += h.Size
		return p.add(ctx, name, h, r, h.Size)
	})
	if err == nil && len(twins) > 0 {
		err = walk(ctx, src, id, func(name string, h *tar.Header, r io.Reader) error {
			names := twins[name]
			if len(names) == 0 || !isLink(h) && !isFile(h) {
				return nil
			}
			delete(twins, name)
			done.Bytes += h.Size * int64(len(names))
			return p.addAll(ctx, names, h, r)
		})
		if err == nil && len(twins) > 0 {
			err = fmt.Errorf("%d fichier(s) lié(s) à un autre introuvable(s) dans la sauvegarde", len(twins))
		}
	}
	if err == nil {
		err = p.flush(ctx)
	}
	return done, err
}

// packer fills pieces small enough for the target.
type packer struct {
	dst   core.Place
	max   int64 // of a piece
	limit int64 // of a file alone in its piece, 0 for none
	dir   string
	f     *os.File
	gz    *gzip.Writer
	tw    *tar.Writer
	files int
	plain int64 // bytes put in, not compressed
}

func newPacker(dst core.Place, limit int64, dir string) *packer {
	p := &packer{dst: dst, max: UsualPiece, limit: limit, dir: dir}
	if limit > 0 {
		p.max = min(limit, UsualPiece)
	}
	return p
}

var errTooBig = errors.New("too big for the node")

// pieceWriter stops a piece once the node cannot take it, instead of filling the
// disk of this machine first.
type pieceWriter struct {
	w    io.Writer
	left int64
}

func (c *pieceWriter) Write(b []byte) (int, error) {
	if c.left -= int64(len(b)); c.left < 0 {
		return 0, errTooBig
	}
	return c.w.Write(b)
}

// overhead: what tar and gzip may add to a file, at most.
func overhead(n int64) int64 { return 64<<10 + n>>10 }

func (p *packer) add(ctx context.Context, name string, h *tar.Header, r io.Reader, n int64) error {
	// Compression only helps: what goes in is counted as it is, unless the
	// file is alone in its piece.
	if p.files > 0 && p.plain+n+overhead(p.plain+n) > p.max {
		if err := p.flush(ctx); err != nil {
			return err
		}
	}
	if p.f == nil {
		if n > p.max {
			need := n
			if p.limit > 0 {
				need = min(n, p.limit)
			}
			if err := Workspace(p.dir, need); err != nil {
				return fmt.Errorf("%s : %w", name, err)
			}
		}
		f, err := os.CreateTemp(p.dir, "cairn-piece-*")
		if err != nil {
			return err
		}
		_ = os.Remove(f.Name()) // where the system allows it, so that a crash leaves nothing
		var to io.Writer = f
		if p.limit > 0 {
			to = &pieceWriter{f, p.limit}
		}
		// Twice as fast as the usual level, for about a tenth more to send: on
		// a big server, compressing was the slowest part.
		gz, err := gzip.NewWriterLevel(to, gzip.BestSpeed)
		if err != nil {
			f.Close()
			return err
		}
		p.f, p.gz = f, gz
		p.tw = tar.NewWriter(p.gz)
	}
	typ := h.Typeflag
	if isFile(h) {
		typ = tar.TypeReg
	}
	out := tar.Header{Typeflag: typ, Name: name, Linkname: h.Linkname, Mode: h.Mode & 0o777, Size: n, ModTime: h.ModTime, Format: tar.FormatPAX}
	if isFolder(h) {
		out.Name += "/"
	}
	if err := p.tw.WriteHeader(&out); err != nil {
		return err
	}
	err := func() error {
		if r != nil {
			if _, err := io.Copy(p.tw, r); err != nil {
				return err
			}
		}
		p.files++
		p.plain += n + 1024 // its header and its padding
		if p.plain+overhead(p.plain) > p.max {
			return p.flush(ctx)
		}
		return nil
	}()
	if errors.Is(err, errTooBig) { // alone and big: only its real size counts
		return fmt.Errorf("fichier trop gros pour le node de destination : %s (%s, limite d'envoi %s). Augmente la limite d'envoi du node", name, Size(n), Size(p.limit))
	}
	return err
}

// addAll adds the same file under several names.
func (p *packer) addAll(ctx context.Context, names []string, h *tar.Header, r io.Reader) error {
	if isLink(h) {
		for _, n := range names {
			if err := p.add(ctx, n, h, nil, 0); err != nil {
				return err
			}
		}
		return nil
	}
	if len(names) == 1 {
		return p.add(ctx, names[0], h, r, h.Size)
	}
	if err := Workspace(p.dir, h.Size); err != nil {
		return fmt.Errorf("%s : %w", names[0], err)
	}
	f, err := os.CreateTemp(p.dir, "cairn-twin-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := io.Copy(f, r); err != nil {
		return err
	}
	for _, n := range names {
		if err := p.add(ctx, n, h, io.NewSectionReader(f, 0, h.Size), h.Size); err != nil {
			return err
		}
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
	// A copy of hours meets a cut sooner or later: the piece is still here.
	for try := 1; ; try++ {
		err := p.dst.Unpack(ctx, n, io.NewSectionReader(p.f, 0, n))
		if err == nil || try == 3 || ctx.Err() != nil || !passing(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(try) * retryWait):
		}
	}
}

// passing: a network that fell, or a node that was away for a moment. What a
// panel refuses, it refuses again.
func passing(err error) bool {
	var se *httpx.StatusError
	if errors.As(err, &se) {
		return se.Code >= 502 && se.Code <= 504
	}
	var ne net.Error
	return errors.As(err, &ne) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
}

func (p *packer) drop() {
	if p.f != nil {
		p.f.Close()
		os.Remove(p.f.Name())
	}
	*p = packer{dst: p.dst, max: p.max, limit: p.limit, dir: p.dir}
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
