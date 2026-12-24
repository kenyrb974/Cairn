package selfbackup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Target is the database, written. Nothing it holds changes before Commit.
type Target interface {
	Source
	KnownSchema() int
	Count(ctx context.Context, collection string) (int64, error)
	// Running tells whether a console uses this database now, and since
	// when it last said so.
	Running(ctx context.Context) (bool, time.Time, error)
	// SetRestoring marks the database: no other Cairn opens it meanwhile.
	SetRestoring(ctx context.Context, on bool) error
	Restoring(ctx context.Context) (bool, error)
	Stage(ctx context.Context, collection string, docs [][]byte) error
	StagedCount(ctx context.Context, collection string) (int64, error)
	DropStaged(ctx context.Context) error
	// Commit replaces the collections by the staged ones, empties the
	// others and sets the schema version.
	Commit(ctx context.Context, collections []string, schema int) error
}

// KeyFile is a sealing key of this machine.
type KeyFile struct {
	Name string // FileKey or FilePortalKey
	Path string
	Env  string // variable that replaces the file
	Set  []byte // the key that variable gives, nil when it is empty
}

// Place is where a backup is restored.
type Place struct {
	DB            Target
	Database      string
	Keys          []KeyFile
	Dir           string // folder of cairn.json, for the files next to it
	ExtensionsDir string
	Current       func() (Content, error) // what is there now, for the copy made before
	Before        *Folder                 // where that copy goes
	Now           func() time.Time
}

// besides are the files put back next to cairn.json.
var besides = []string{FileConfig, FileFinance, FileTasks, FileMapping}

type action string

const (
	actionNew    action = "écrit"
	actionSame   action = "déjà identique"
	actionSwap   action = "remplacé, l'ancien est gardé à côté"
	actionBeside action = "différent : le tien est gardé, celui de la sauvegarde est écrit à côté, en .restaure"
)

// FilePlan is what happens to one file.
type FilePlan struct {
	Name   string
	Path   string
	Action string

	do   action
	data []byte
	key  bool
}

// Plan is what a restore would do. Making it reads the whole backup and
// changes nothing.
type Plan struct {
	Summary  *Summary
	Current  map[string]int64
	Files    []FilePlan
	Problems []string // each one stops the restore
	Notes    []string
	Resume   bool // an earlier restore was cut

	file     string
	password string
	place    Place
}

// Empty: there is nothing to lose in the database.
func (p *Plan) Empty() bool {
	for coll, n := range p.Current {
		if n > 0 && coll != "audit" { // opening a new database may write there
			return false
		}
	}
	return true
}

func Prepare(ctx context.Context, file, password string, pl Place) (*Plan, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	p := &Plan{Current: map[string]int64{}, file: file, password: password, place: pl}
	files := map[string][]byte{}
	p.Summary, err = walk(ctx, f, password, visitor{file: func(name string, data []byte) error { files[name] = data; return nil }})
	if err != nil {
		return nil, err
	}
	stop := func(format string, a ...any) { p.Problems = append(p.Problems, fmt.Sprintf(format, a...)) }
	m := p.Summary.Manifest
	if m.Schema > pl.DB.KnownSchema() {
		stop("la sauvegarde vient d'un Cairn plus récent (%s) : mets d'abord Cairn à jour", m.Cairn)
	}
	known := pl.DB.Collections()
	for _, c := range m.Collections {
		if !slices.Contains(known, c) {
			stop("la sauvegarde contient des données que cette version ne connaît pas (%s) : mets d'abord Cairn à jour", c)
		}
	}
	if on, at, err := pl.DB.Running(ctx); err != nil {
		return nil, err
	} else if on {
		stop("un Cairn utilise cette base (dernier signe à %s) : arrête-le, attends deux minutes s'il a été coupé brutalement, puis recommence", at.Local().Format("15:04:05"))
	}
	if p.Resume, err = pl.DB.Restoring(ctx); err != nil {
		return nil, err
	}
	for _, c := range known {
		if p.Current[c], err = pl.DB.Count(ctx, c); err != nil {
			return nil, err
		}
	}
	for _, k := range pl.Keys {
		data, ok := files[k.Name]
		if !ok {
			continue
		}
		if k.Set != nil {
			if !bytes.Equal(bytes.TrimSpace(k.Set), bytes.TrimSpace(data)) {
				stop("la variable %s de cette machine n'est pas la clé de la sauvegarde : mets-y la même valeur que sur l'ancienne installation, ou retire-la pour que Cairn écrive le fichier %s", k.Env, k.Path)
			}
			continue
		}
		p.Files = append(p.Files, planFile(k.Name, k.Path, data, true))
	}
	for _, name := range besides {
		if data, ok := files[name]; ok {
			p.Files = append(p.Files, planFile(name, filepath.Join(pl.Dir, name), data, false))
		}
	}
	for _, name := range p.Summary.Files {
		if strings.HasPrefix(name, "ca/") {
			p.Notes = append(p.Notes, "certificats : à remettre à la main à l'endroit que dit cairn.json, après « cairn selfbackup extract »")
			break
		}
	}
	if len(m.Env) > 0 {
		p.Notes = append(p.Notes, "variables d'environnement à remplir, elles ne sont pas dans la sauvegarde : "+strings.Join(m.Env, ", "))
	}
	return p, nil
}

func planFile(name, path string, data []byte, key bool) FilePlan {
	f := FilePlan{Name: name, Path: path, data: data, key: key, do: actionNew}
	old, err := os.ReadFile(path)
	switch {
	case err == nil && bytes.Equal(bytes.TrimSpace(old), bytes.TrimSpace(data)):
		f.do = actionSame
	case err == nil && key, err != nil && !errors.Is(err, fs.ErrNotExist) && key:
		f.do = actionSwap
	case !errors.Is(err, fs.ErrNotExist):
		f.do = actionBeside
	}
	f.Action = string(f.do)
	return f
}

// Result is what a restore did.
type Result struct {
	Before string // copy of what was there, "" when there was nothing
	Notes  []string
}

const (
	staged   = ".restauration" // written, not in use yet
	restored = ".restaure"
)

// Apply restores. Until the database is swapped, a failure leaves
// everything as it was. After that, the database stays marked and the same
// command finishes the work; the caller removes the mark at the very end.
func (p *Plan) Apply(ctx context.Context, step func(string)) (*Result, error) {
	if len(p.Problems) > 0 {
		return nil, errors.New(p.Problems[0])
	}
	pl, res := p.place, &Result{}
	stamp := pl.Now().Format(stampFmt)
	f, err := os.Open(p.file)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	if !p.Empty() && !p.Resume {
		step("copie de sécurité de l'état actuel")
		c, err := pl.Current()
		if err != nil {
			return nil, fmt.Errorf("copie de sécurité impossible, rien n'a été restauré : %w", err)
		}
		c.Full = true
		to, err := NewRecipient(p.password)
		if err != nil {
			return nil, err
		}
		b, _, err := pl.Before.create(ctx, to, c, beforeTag)
		if err != nil {
			return nil, fmt.Errorf("copie de sécurité impossible, rien n'a été restauré : %w", err)
		}
		res.Before = filepath.Join(pl.Before.Dir, b.Name)
	}

	// 1. Everything is written next to what it replaces.
	step("écriture des clés et des extensions, à côté des actuelles")
	var undo []string
	clean := func() {
		for _, path := range undo {
			_ = os.RemoveAll(path)
		}
	}
	for _, k := range p.Files {
		if !k.key || k.do == actionSame {
			continue
		}
		if err := writeLike(k.Path+staged, k.Path, k.data); err != nil {
			clean()
			return nil, fmt.Errorf("la clé %s ne peut pas être écrite, rien n'a été restauré : %w", k.Name, err)
		}
		undo = append(undo, k.Path+staged)
	}
	extStage := pl.ExtensionsDir + staged
	if p.Summary.Extensions > 0 {
		if err := os.RemoveAll(extStage); err != nil {
			clean()
			return nil, err
		}
		undo = append(undo, extStage)
		if err := makeDirLike(extStage, pl.ExtensionsDir); err != nil {
			clean()
			return nil, fmt.Errorf("le dossier des extensions ne peut pas être écrit, rien n'a été restauré : %w", err)
		}
	}
	started, err := pl.DB.Restoring(ctx)
	if err != nil {
		clean()
		return nil, err
	}
	if err := pl.DB.SetRestoring(ctx, true); err != nil {
		clean()
		return nil, err
	}
	fail := func(err error) (*Result, error) {
		clean()
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_ = pl.DB.DropStaged(c)
		if !started { // otherwise an earlier one is still to be finished
			_ = pl.DB.SetRestoring(c, false)
		}
		return nil, fmt.Errorf("rien n'a été remplacé : %w", err)
	}
	step("chargement de la base, à côté de l'actuelle")
	if err := pl.DB.DropStaged(ctx); err != nil {
		return fail(err)
	}
	var batch [][]byte
	var size int
	var coll string
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		err := pl.DB.Stage(ctx, coll, batch)
		batch, size = nil, 0
		return err
	}
	sum, err := walk(ctx, f, p.password, visitor{
		doc: func(c string, doc []byte) error {
			if c != coll || size+len(doc) > segmentSize || len(batch) == 1000 {
				if err := flush(); err != nil {
					return err
				}
				coll = c
			}
			batch, size = append(batch, doc), size+len(doc)
			return nil
		},
		ext: func(name string, mode fs.FileMode, r io.Reader) error { return writeExt(extStage, name, mode, r) },
	})
	if err == nil {
		err = flush()
	}
	if err != nil {
		return fail(err)
	}
	if sum.Total() != p.Summary.Total() || !sum.Manifest.CreatedAt.Equal(p.Summary.Manifest.CreatedAt) {
		return fail(errors.New("le fichier a changé pendant la restauration"))
	}
	for c, want := range sum.Documents {
		got, err := pl.DB.StagedCount(ctx, c)
		if err == nil && got != want {
			err = fmt.Errorf("%s : %d documents écrits sur %d", c, got, want)
		}
		if err != nil {
			return fail(err)
		}
	}
	if p.Summary.Extensions > 0 {
		if err := ownLike(extStage, pl.ExtensionsDir); err != nil {
			return fail(err)
		}
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}

	// 2. The swap, no longer interrupted by Ctrl-C.
	step("remplacement de la base")
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	again := func(err error) (*Result, error) {
		return res, fmt.Errorf("restauration interrompue pendant le remplacement : %w. Cairn refuse de démarrer sur cette base tant qu'elle n'est pas finie : relance la même commande", err)
	}
	if err := pl.DB.Commit(c, sum.Manifest.Collections, sum.Manifest.Schema); err != nil {
		return again(err)
	}
	step("remplacement des clés et des fichiers")
	for _, k := range p.Files {
		if !k.key || k.do == actionSame {
			continue
		}
		if err := swap(k.Path, k.Path+staged, k.Path+".avant-"+stamp); err != nil {
			return again(err)
		}
	}
	// Extensions the backup does not know are moved away too.
	if _, err := os.Stat(filepath.Join(pl.ExtensionsDir, "packages")); p.Summary.Extensions > 0 || err == nil {
		if p.Summary.Extensions == 0 {
			if err := makeDirLike(extStage, pl.ExtensionsDir); err != nil {
				return again(err)
			}
		}
		if err := swap(pl.ExtensionsDir, extStage, pl.ExtensionsDir+".avant-"+stamp); err != nil {
			return again(err)
		}
	}
	for _, x := range p.Files {
		if x.key || x.do == actionSame {
			continue
		}
		path := x.Path
		if x.do == actionBeside {
			path += restored
		}
		if err := writeLike(path, x.Path, x.data); err != nil {
			res.Notes = append(res.Notes, fmt.Sprintf("%s n'a pas pu être écrit (%v) : récupère-le avec « cairn selfbackup extract »", x.Name, err))
		}
	}
	return res, nil
}

// swap puts next in place of path, whose former content is kept in old, or
// in old-2, old-3... when an earlier restore of the same second took it.
func swap(path, next, old string) error {
	for i, base := 2, old; ; i++ {
		if _, err := os.Lstat(old); err != nil {
			break
		}
		old = fmt.Sprintf("%s-%d", base, i)
	}
	err := os.Rename(path, old)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if rerr := os.Rename(next, path); rerr != nil {
		if err == nil {
			_ = os.Rename(old, path)
		}
		return rerr
	}
	return nil
}

// writeLike writes a private file, for the account that will read it.
func writeLike(path, like string, data []byte) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = ownLike(path, like)
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

// makeDirLike makes an empty folder of extensions.
func makeDirLike(dir, like string) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	for _, d := range []string{dir, filepath.Join(dir, "packages"), filepath.Join(dir, "logs"), filepath.Join(dir, "data-copies")} {
		if err := os.Mkdir(d, 0o755); err != nil {
			return err
		}
	}
	return ownLike(dir, like)
}

// writeExt writes a file of the extensions. name was checked by read.
func writeExt(dir, name string, mode fs.FileMode, r io.Reader) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	rel := filepath.FromSlash(name)
	if err := root.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
		return err
	}
	f, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode|0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// Extract writes the files of a backup, keys included, in a new folder.
func Extract(ctx context.Context, file, password, dir string) (*Summary, error) {
	if _, err := Verify(ctx, file, password); err != nil {
		return nil, err // nothing is written from a damaged one
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return walk(ctx, f, password, visitor{file: func(name string, data []byte) error {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		return os.WriteFile(path, data, 0o600)
	}})
}
