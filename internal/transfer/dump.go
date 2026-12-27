package transfer

import (
	"archive/tar"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/dbcopy"
)

// The databases of a server, written as files among its own just before an
// archive is made: the archive then holds everything, and Cairn keeps no copy.

// maxDump is for one file of a dump, compressed. Cairn holds one at a time.
const maxDump = 256 << 20

// ErrNoDumpRoom: the disk of the server is too full for the files of its databases.
var ErrNoDumpRoom = errors.New("plus assez de place sur le disque du serveur pour y écrire cette base")

// Dumped is one database, written whole when Problem is "".
type Dumped struct {
	Name    string
	Tables  int
	Rows    int64
	Left    []Left // in a database that was written
	Problem string
}

// dumpReadme is found by whoever opens the archive.
const dumpReadme = "Bases de données du serveur, écrites par Cairn juste avant l'archive.\r\n" +
	"Pour en remettre une dans une base MySQL ou MariaDB vide :\r\n" +
	"  gunzip -c NOM/*.sql.gz | mysql -h ADRESSE -u COMPTE -p BASE\r\n\r\n" +
	"The databases of the server, written by Cairn just before the archive.\r\n" +
	"To put one back into an empty MySQL or MariaDB database:\r\n" +
	"  gunzip -c NAME/*.sql.gz | mysql -h ADDRESS -u ACCOUNT -p DATABASE\r\n"

// Dump writes the databases of dst in folder, which must be new there. One
// that cannot be read is told and leaves nothing behind. want is what the
// archive must hold for it to be good.
func Dump(ctx context.Context, dst core.Place, by DatabaseCopier, folder, tmp string, progress func(rows int64)) (want Contents, done []Dumped, err error) {
	from, ok := dst.(core.DatabaseSource)
	broom, clean := dst.(core.FolderRemover)
	if !ok || !clean {
		return nil, nil, errors.New("le système de ce serveur ne permet pas d'y écrire ses bases de données")
	}
	list, err := from.Databases(ctx)
	if err != nil || len(list) == 0 {
		return nil, nil, err
	}
	st, err := dst.State(ctx)
	if err != nil {
		return nil, nil, err
	}
	want = Contents{}
	p := &packer{dst: dst, max: st.MaxPiece, dir: tmp}
	defer p.drop()
	name := path.Join(folder, "LISEZMOI.txt")
	sum := sha256.Sum256([]byte(dumpReadme))
	if err := p.add(ctx, name, plainFile(), strings.NewReader(dumpReadme), int64(len(dumpReadme))); err != nil {
		return nil, nil, err
	}
	if err := p.flush(ctx); err != nil {
		return nil, nil, err
	}
	want[name] = File{Size: int64(len(dumpReadme)), Print: string(sum[:])}

	free := int64(-1)
	if st.DiskTotal > 0 {
		free = max(0, st.DiskTotal-st.DiskUsed)
	}
	taken := map[string]bool{}
	var rows int64
	for _, d := range list {
		at := cmp.Or(DatabaseName(d.Name), "base")
		for i := 2; taken[at]; i++ {
			at = DatabaseName(d.Name) + "-" + strconv.Itoa(i)
		}
		taken[at] = true
		w := &dumpFiles{packer: p, folder: path.Join(folder, at), max: maxDump, free: free}
		if st.MaxPiece > 0 {
			w.max = min(w.max, st.MaxPiece/2) // what gzip still holds is not counted
		}
		one := Dumped{Name: d.Name}
		res, err := by.Dump(ctx, d, w, func() error { return w.cut(ctx) }, func(n int64) {
			if progress != nil {
				progress(rows + n)
			}
		})
		if err == nil {
			err = w.end(ctx)
		}
		w.drop()
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if err != nil {
			one.Problem = err.Error()
			if err := broom.RemoveFolder(ctx, w.folder); err != nil {
				return nil, nil, fmt.Errorf("base %s à moitié écrite, et ses fichiers ne peuvent pas être retirés : %w", d.Name, err)
			}
		} else {
			one.Tables, one.Rows = res.Tables, res.Rows
			for _, l := range res.Left {
				one.Left = append(one.Left, Left{Name: l.Name, Why: l.Why})
			}
			for name, f := range w.done {
				want[name] = f
			}
			free, rows = w.free, rows+res.Rows
		}
		done = append(done, one)
	}
	return want, done, nil
}

// Dump writes d, a MySQL or MariaDB database: see dbcopy.Dump.
func (l *Limiter) Dump(ctx context.Context, d core.Database, w io.Writer, cut func() error, progress func(rows int64)) (dbcopy.Result, error) {
	if d.Postgres {
		return dbcopy.Result{}, errors.New("Cairn n'écrit que les bases MySQL et MariaDB dans une archive")
	}
	db, err := l.open(ctx, d)
	if err != nil {
		return dbcopy.Result{}, err
	}
	defer db.Close()
	return dbcopy.Dump(ctx, db, w, cut, func(done, _ int64) { progress(done) })
}

// Under is what a folder holds.
func (c Contents) Under(folder string) Contents {
	out := Contents{}
	for name, f := range c {
		if strings.HasPrefix(name, folder+"/") {
			out[name] = f
		}
	}
	return out
}

// Fingerprint is the same for the same files.
func (c Contents) Fingerprint() string {
	h := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(c)) {
		fmt.Fprintf(h, "%q %q %d\n", name, c[name].Print, c[name].Size)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func plainFile() *tar.Header {
	return &tar.Header{Typeflag: tar.TypeReg, Mode: 0o600, ModTime: time.Now()}
}

// dumpFiles writes 001.sql.gz and so on. Each is sent, then forgotten, before
// the next one starts.
type dumpFiles struct {
	packer *packer
	folder string
	max    int64
	free   int64 // on the disk of the server, -1 without a limit
	n      int
	f      *os.File
	gz     *gzip.Writer
	done   Contents
}

func (w *dumpFiles) Write(b []byte) (int, error) {
	if w.f == nil {
		f, err := os.CreateTemp(w.packer.dir, "cairn-dump-*")
		if err != nil {
			return 0, err
		}
		_ = os.Remove(f.Name()) // where the system allows it, so that a crash leaves nothing
		w.f, w.gz = f, gzip.NewWriter(f)
		if _, err := io.WriteString(w.gz, dbcopy.DumpHead); err != nil {
			return 0, err
		}
	}
	return w.gz.Write(b)
}

// cut sends the file if it is big enough.
func (w *dumpFiles) cut(ctx context.Context) error {
	if err := ctx.Err(); err != nil || w.f == nil {
		return err
	}
	if n, err := w.f.Seek(0, io.SeekCurrent); err != nil || n < w.max {
		return err
	}
	return w.end(ctx)
}

func (w *dumpFiles) end(ctx context.Context) error {
	if w.f == nil {
		return nil
	}
	defer w.drop()
	if err := w.gz.Close(); err != nil {
		return err
	}
	n, err := w.f.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	if w.free >= 0 && w.free < 2*n+overhead(n) { // the piece that brings it takes as much for a moment
		return ErrNoDumpRoom
	}
	if _, err := w.f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	w.n++
	name := fmt.Sprintf("%s/%03d.sql.gz", w.folder, w.n)
	sum := sha256.New()
	if err := w.packer.add(ctx, name, plainFile(), io.TeeReader(w.f, sum), n); err != nil {
		return err
	}
	if err := w.packer.flush(ctx); err != nil {
		return err
	}
	if w.done == nil {
		w.done = Contents{}
	}
	w.done[name] = File{Size: n, Print: string(sum.Sum(nil))}
	if w.free >= 0 {
		w.free -= n
	}
	return nil
}

func (w *dumpFiles) drop() {
	if w.f != nil {
		w.f.Close()
		os.Remove(w.f.Name())
		w.f, w.gz = nil, nil
	}
}
