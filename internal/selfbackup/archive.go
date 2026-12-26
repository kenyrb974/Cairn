package selfbackup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Content of the archive, in this order:
//
//	manifest.json             what follows, and where it comes from
//	db/<collection>/<n>.bson  documents one after the other, like mongodump
//	files/<name>              cairn.json, finance.json, keys, certificates
//	extensions/<path>         programs and copies of data of the extensions
//	end.json                  how many documents and files there must be
const (
	manifestName = "manifest.json"
	endName      = "end.json"
	dbDir        = "db/"
	filesDir     = "files/"
	extDir       = "extensions/"

	formatVersion = 1
	segmentSize   = 4 << 20
	maxDoc        = 16<<20 + 16<<10 // MongoDB's own limit
	maxFile       = 16 << 20        // of files/, kept in memory
)

// Names in files/ that the restore puts back by itself.
const (
	FileConfig    = "cairn.json"
	FileFinance   = "finance.json"
	FileTasks     = "tasks.json"
	FileMapping   = "mapping.json"
	FileKey       = "cairn.key"
	FilePortalKey = "portal.key"
)

// Source is the database, read.
type Source interface {
	Collections() []string
	SchemaVersion(ctx context.Context) (int, error)
	// Dump hands every document of a collection, in BSON. Unless full, of
	// the inventories only the newest and one per day of the last month.
	Dump(ctx context.Context, collection string, full bool, fn func(doc []byte) error) error
}

// File is a file of Cairn to save. Path is read, unless Data is set.
type File struct {
	Name string
	Path string
	Data []byte
}

// Content is everything a backup holds.
type Content struct {
	DB            Source
	Files         []File
	ExtensionsDir string
	// Progress, when set, hears how many parts are done.
	Progress func(done, total int)
	Env      []string // variables to set again by hand: never their values
	Version  string   // of Cairn
	Database string
	Full     bool // every inventory
}

type Manifest struct {
	Format      int       `json:"format"`
	Cairn       string    `json:"cairn"`
	Schema      int       `json:"schema"`
	CreatedAt   time.Time `json:"created_at"`
	Database    string    `json:"database"`
	Full        bool      `json:"full"`
	Collections []string  `json:"collections"`
	Env         []string  `json:"env,omitempty"`
}

type trailer struct {
	Documents map[string]int64 `json:"documents"`
	Files     int              `json:"files"`
}

// Summary is what a complete read of an archive found.
type Summary struct {
	Manifest   Manifest
	Documents  map[string]int64
	Files      []string // names in files/
	Extensions int      // files
}

func (s *Summary) Total() (n int64) {
	for _, c := range s.Documents {
		n += c
	}
	return n
}

// write puts c in w, in clear: w is always a sealer.
// progress counts the collections, then one part more: the backup is read again.
func (c Content) progress(done, collections int) {
	if c.Progress != nil {
		c.Progress(done, collections+1)
	}
}

func write(ctx context.Context, w io.Writer, c Content, now time.Time) (*Summary, error) {
	schema, err := c.DB.SchemaVersion(ctx)
	if err != nil {
		return nil, err
	}
	m := Manifest{Format: formatVersion, Cairn: c.Version, Schema: schema, CreatedAt: now.UTC().Truncate(time.Second),
		Database: c.Database, Full: c.Full, Collections: c.DB.Collections(), Env: c.Env}
	zw := gzip.NewWriter(w)
	tw := tar.NewWriter(zw)
	put := func(name string, data []byte, mode int64) error {
		if err := tw.WriteHeader(&tar.Header{Name: name, Size: int64(len(data)), Mode: mode, ModTime: m.CreatedAt, Format: tar.FormatPAX}); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	if err := put(manifestName, raw, 0o600); err != nil {
		return nil, err
	}
	sum := &Summary{Manifest: m, Documents: map[string]int64{}}
	for i, coll := range m.Collections {
		c.progress(i, len(m.Collections))
		var seg bytes.Buffer
		part := 0
		flush := func() error {
			if seg.Len() == 0 {
				return nil
			}
			part++
			err := put(fmt.Sprintf("%s%s/%06d.bson", dbDir, coll, part), seg.Bytes(), 0o600)
			seg.Reset()
			return err
		}
		sum.Documents[coll] = 0
		err := c.DB.Dump(ctx, coll, c.Full, func(doc []byte) error {
			if seg.Len()+len(doc) > segmentSize {
				if err := flush(); err != nil {
					return err
				}
			}
			sum.Documents[coll]++
			seg.Write(doc)
			return nil
		})
		if err == nil {
			err = flush()
		}
		if err != nil {
			return nil, fmt.Errorf("%s : %w", coll, err)
		}
	}
	for _, f := range c.Files {
		data := f.Data
		if data == nil {
			data, err = os.ReadFile(f.Path)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("fichier %s : %w", f.Name, err)
			}
		}
		if len(data) > maxFile {
			return nil, fmt.Errorf("fichier %s trop gros", f.Name)
		}
		if err := put(filesDir+f.Name, data, 0o600); err != nil {
			return nil, err
		}
		sum.Files = append(sum.Files, f.Name)
	}
	// Journals are left out, and what an installation under way writes.
	for _, part := range []string{"packages", "data-copies"} {
		if c.ExtensionsDir == "" {
			break
		}
		err := filepath.WalkDir(filepath.Join(c.ExtensionsDir, part), func(p string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			rel, err := filepath.Rel(c.ExtensionsDir, p)
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			sum.Extensions++
			return put(extDir+filepath.ToSlash(rel), data, int64(info.Mode().Perm()&0o755))
		})
		if err != nil {
			return nil, fmt.Errorf("extensions : %w", err)
		}
	}
	raw, err = json.Marshal(trailer{Documents: sum.Documents, Files: len(sum.Files) + sum.Extensions})
	if err != nil {
		return nil, err
	}
	if err := put(endName, raw, 0o600); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return sum, zw.Close()
}

// visitor receives the content of an archive as it is read. What it was
// given is only certain once read returned without error.
type visitor struct {
	manifest func(Manifest) error
	doc      func(collection string, doc []byte) error
	file     func(name string, data []byte) error
	ext      func(name string, mode fs.FileMode, r io.Reader) error
}

// read goes through a whole archive and checks it is complete.
func read(ctx context.Context, clear io.Reader, v visitor) (*Summary, error) {
	sum, err := readAll(ctx, clear, v)
	switch {
	case err == nil:
		return sum, nil
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, gzip.ErrHeader), errors.Is(err, gzip.ErrChecksum), errors.Is(err, tar.ErrHeader):
		return nil, ErrDamaged
	}
	return nil, err
}

func readAll(ctx context.Context, clear io.Reader, v visitor) (*Summary, error) {
	zr, err := gzip.NewReader(clear)
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(zr)
	sum := &Summary{Documents: map[string]int64{}}
	seen := map[string]bool{}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := tr.Next()
		if err != nil { // io.EOF too: end.json comes last
			return nil, err
		}
		if h.Typeflag != tar.TypeReg || !fs.ValidPath(h.Name) || strings.ContainsAny(h.Name, "\\:\x00") || !filepath.IsLocal(filepath.FromSlash(h.Name)) || seen[strings.ToLower(h.Name)] {
			return nil, ErrDamaged
		}
		seen[strings.ToLower(h.Name)] = true
		if len(seen) == 1 {
			if h.Name != manifestName || h.Size > maxFile {
				return nil, ErrFormat
			}
			if err := json.NewDecoder(tr).Decode(&sum.Manifest); err != nil || sum.Manifest.Format != formatVersion {
				return nil, ErrFormat
			}
			for _, c := range sum.Manifest.Collections {
				sum.Documents[c] = 0
			}
			if v.manifest != nil {
				if err := v.manifest(sum.Manifest); err != nil {
					return nil, err
				}
			}
			continue
		}
		switch {
		case strings.HasPrefix(h.Name, dbDir):
			coll := path.Base(path.Dir(h.Name))
			if _, ok := sum.Documents[coll]; !ok || path.Dir(h.Name) != dbDir+coll {
				return nil, ErrDamaged
			}
			for {
				doc, err := nextDoc(tr)
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					return nil, err
				}
				sum.Documents[coll]++
				if v.doc != nil {
					if err := v.doc(coll, doc); err != nil {
						return nil, err
					}
				}
			}
		case strings.HasPrefix(h.Name, filesDir):
			if h.Size > maxFile {
				return nil, ErrDamaged
			}
			data, err := io.ReadAll(tr)
			if err != nil {
				return nil, err
			}
			name := strings.TrimPrefix(h.Name, filesDir)
			sum.Files = append(sum.Files, name)
			if v.file != nil {
				if err := v.file(name, data); err != nil {
					return nil, err
				}
			}
		case strings.HasPrefix(h.Name, extDir):
			sum.Extensions++
			if v.ext != nil {
				if err := v.ext(strings.TrimPrefix(h.Name, extDir), fs.FileMode(h.Mode&0o755), tr); err != nil {
					return nil, err
				}
			}
			if _, err := io.Copy(io.Discard, tr); err != nil {
				return nil, err
			}
		case h.Name == endName:
			var t trailer
			if err := json.NewDecoder(tr).Decode(&t); err != nil {
				return nil, ErrDamaged
			}
			if !maps.Equal(t.Documents, sum.Documents) || t.Files != len(sum.Files)+sum.Extensions {
				return nil, ErrDamaged
			}
			if _, err := tr.Next(); !errors.Is(err, io.EOF) {
				return nil, ErrDamaged
			}
			// To the very end: the last chunk proves nothing was cut.
			if _, err := io.Copy(io.Discard, zr); err != nil {
				return nil, err
			}
			if _, err := io.Copy(io.Discard, clear); err != nil {
				return nil, err
			}
			slices.Sort(sum.Files)
			return sum, nil
		default:
			return nil, ErrFormat
		}
	}
}

// nextDoc reads one BSON document: its length comes first.
func nextDoc(r io.Reader) ([]byte, error) {
	var size [4]byte
	if n, err := io.ReadFull(r, size[:]); err != nil {
		if n == 0 && errors.Is(err, io.EOF) {
			return nil, io.EOF
		}
		return nil, ErrDamaged
	}
	n := binary.LittleEndian.Uint32(size[:])
	if n < 5 || n > maxDoc {
		return nil, ErrDamaged
	}
	doc := make([]byte, n)
	copy(doc, size[:])
	if _, err := io.ReadFull(r, doc[4:]); err != nil {
		return nil, ErrDamaged
	}
	return doc, nil
}
