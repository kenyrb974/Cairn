package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/transfer"
)

// The files of a server in one archive, for a customer who leaves or for
// ourselves. The panel makes and keeps it, Cairn reads it once whole to
// know that it is good, then hands it over without keeping a copy.

const (
	exportsPath = transfersPath + "/exports"
	jobExport   = "server.export"
	jobExpire   = "server.export.expire"
	// exportTime is for one download: a big server on a slow line.
	exportTime = 12 * time.Hour
)

// exportKeeps are the days an archive may stay on its panel.
var exportKeeps = []int{1, 7, 30}

func exportURL(id string) string { return exportsPath + "/" + url.PathEscape(id) }

func (s *Server) exportRoutes(mux *http.ServeMux) {
	const p = store.PermInfra
	mux.HandleFunc("GET "+transfersPath+"/exporter", s.writer(p, s.exportNew))
	mux.HandleFunc("POST "+transfersPath+"/exporter", s.writer(p, s.exportStart))
	mux.HandleFunc("GET "+exportsPath+"/{id}", s.space(p, s.exportPage))
	// The files of a customer, with what they hold: not for those who only read.
	mux.HandleFunc("GET "+exportsPath+"/{id}/archive", s.writer(p, s.exportDownload))
	mux.HandleFunc("POST "+exportsPath+"/{id}/supprimer", s.writer(p, s.exportDelete))
}

// --- the operation ----------------------------------------------------------------------

func (s *Server) planExport(ctx context.Context, j store.Job) ([]jobs.Step, error) {
	e, err := s.transferStore().Export(ctx, j.Subject)
	if err != nil {
		return nil, err
	}
	if e.State != store.ExportMaking {
		return nil, errors.New("cet export a changé entre-temps")
	}
	inv, _, err := s.loadInventory(ctx)
	if err != nil {
		return nil, err
	}
	src, err := s.place(ctx, inv, e.Server)
	if err != nil {
		return nil, err
	}
	x := &exporting{s: s, e: e, src: src}
	step := func(key, label string, fn func(ctx context.Context, p *jobs.Progress) error) jobs.Step {
		return s.exportStep(j, e.Server, key, label, fn)
	}
	archive := step("archive", "Faire l'archive sur le panel", func(ctx context.Context, _ *jobs.Progress) error { return x.archive(ctx) })
	read := step("read", "Relire toute l'archive (Mo)", func(ctx context.Context, p *jobs.Progress) error {
		if err := x.read(ctx, func(n int64) { p.Set(int(n/mega), 0) }); err != nil {
			return err
		}
		p.Note(fmt.Sprintf("%d fichier(s), %s", x.e.Files, transfer.Size(x.e.Bytes)))
		return nil
	})
	if !e.WithDatabases {
		return []jobs.Step{archive, read}, nil
	}
	return []jobs.Step{
		step("databases", "Écrire les bases de données sur le serveur (lignes)", func(ctx context.Context, p *jobs.Progress) error {
			err := x.dump(ctx, func(rows int64) { p.Set(int(rows), 0) })
			p.Note(strings.Join(x.told(), " ; "))
			return err
		}),
		archive,
		step("clean", "Retirer du serveur les fichiers des bases", func(ctx context.Context, _ *jobs.Progress) error { return x.clean(ctx) }),
		read,
	}, nil
}

// exporting is an export under way, shared by its steps.
type exporting struct {
	s   *Server
	e   store.Export
	src core.Source
}

func (x *exporting) save(ctx context.Context) error {
	// What was just made on a panel must not be forgotten.
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	saved, err := x.s.transferStore().SaveExport(c, x.e)
	if err == nil {
		x.e = saved
	}
	return err
}

// made tells whether the archive is already there: the steps before it are
// then over.
func (x *exporting) made(ctx context.Context) (bool, error) {
	if x.e.Snapshot == "" {
		return false, nil
	}
	return x.src.HasSnapshot(ctx, x.e.Snapshot)
}

// baseFolder is where the databases are written, new for each export: what
// Cairn removes there is only what it wrote.
func baseFolder(e store.Export) string { return "cairn-bases-" + e.ID }

// dump writes the databases among the files of the server. One that cannot be
// read does not stop the export: it is told.
func (x *exporting) dump(ctx context.Context, progress func(rows int64)) error {
	if ok, err := x.made(ctx); err != nil || ok {
		return err
	}
	st, err := x.src.State(ctx)
	if err != nil {
		return err
	}
	if err := exportable(st); err != nil { // before anything is written
		return err
	}
	dst, ok := x.src.(core.Place)
	if !ok {
		return errors.New("le système de ce serveur ne permet pas d'y écrire ses bases de données")
	}
	if err := x.clean(ctx); err != nil { // of a run that was cut
		return err
	}
	x.e.Folder = baseFolder(x.e)
	if err := x.save(ctx); err != nil {
		return err
	}
	want, done, err := transfer.Dump(ctx, dst, x.s.copier(transfer.NewLimiter(0)), x.e.Folder, os.TempDir(), progress)
	if err != nil {
		return err
	}
	x.e.DumpSum, x.e.Dumps = want.Fingerprint(), nil
	for _, d := range done {
		b := store.ExportedBase{Name: d.Name, Tables: d.Tables, Rows: d.Rows, Problem: d.Problem}
		for i, l := range d.Left {
			if i > 0 {
				b.Left += " ; "
			}
			b.Left += l.Name + " : " + l.Why
		}
		x.e.Dumps = append(x.e.Dumps, b)
	}
	return x.save(ctx)
}

func (x *exporting) told() (out []string) {
	for _, d := range x.e.Dumps {
		if d.Problem != "" {
			out = append(out, d.Name+" : "+d.Problem)
			continue
		}
		out = append(out, fmt.Sprintf("%s : %d table(s), %d ligne(s)", d.Name, d.Tables, d.Rows))
	}
	return out
}

func (x *exporting) archive(ctx context.Context) error {
	if ok, err := x.made(ctx); err != nil || ok {
		return err
	}
	st, err := x.src.State(ctx)
	if err != nil {
		return err
	}
	if err := exportable(st); err != nil {
		return err
	}
	if x.e.Snapshot, err = x.src.Snapshot(ctx, "Cairn : export "+x.e.ID[:min(6, len(x.e.ID))]); err != nil {
		return err
	}
	x.e.Databases = st.Databases
	return x.save(ctx)
}

// clean removes from the server the files of the databases.
func (x *exporting) clean(ctx context.Context) error {
	if x.e.Folder == "" {
		return nil
	}
	if err := removeBases(ctx, x.src, x.e); err != nil {
		return err
	}
	x.e.Folder = ""
	return x.save(ctx)
}

func removeBases(ctx context.Context, src core.Source, e store.Export) error {
	p, ok := src.(core.FolderRemover)
	if !ok || e.Folder != baseFolder(e) {
		return errors.New("Cairn ne peut pas retirer ce dossier du serveur")
	}
	return p.RemoveFolder(ctx, e.Folder)
}

func (x *exporting) read(ctx context.Context, progress func(bytes int64)) error {
	m := &measured{Source: x.src}
	got, err := transfer.Read(ctx, m, x.e.Snapshot, progress)
	if err != nil {
		return err
	}
	if len(got) == 0 {
		return errors.New("l'archive ne contient aucun fichier")
	}
	x.e.Files, x.e.Bytes, x.e.State = len(got), got.Bytes(), store.ExportReady
	x.e.Size, x.e.Sum = m.size, m.sum
	if x.e.DumpSum != "" {
		there := got.Under(baseFolder(x.e)).Fingerprint() == x.e.DumpSum
		for i := range x.e.Dumps {
			if d := &x.e.Dumps[i]; d.Problem == "" && !there {
				d.Problem = "absente de l'archive, ou différente"
			}
		}
		good := 0
		for _, d := range x.e.Dumps {
			if d.Problem == "" {
				good++
			}
		}
		x.e.Databases = max(len(x.e.Dumps), x.e.Databases) - good
	}
	if x.e.Keep == 0 {
		return x.save(ctx)
	}
	at := x.s.Now().UTC().AddDate(0, 0, x.e.Keep)
	x.e.ExpiresAt = &at
	// Asked for first: a date on the page that nothing follows would be worse.
	if _, _, err := x.s.Jobs.Put(ctx, store.Job{Kind: jobExpire, Subject: x.e.ID, By: "Cairn", NotBefore: &at}); err != nil {
		return err
	}
	return x.save(ctx)
}

func (s *Server) exportStep(j store.Job, server, key, label string, fn func(ctx context.Context, p *jobs.Progress) error) jobs.Step {
	return jobs.Step{Key: key, Label: label, Required: true, Alone: true, Timeout: transferStep, Run: func(ctx context.Context, p *jobs.Progress) error {
		err := fn(ctx, p)
		if err != nil && ctx.Err() == nil {
			err = errors.New(transferError(err))
			s.Alerts.ActionFailed(ctx, j.By, j.Kind, server, err.Error())
		}
		return err
	}}
}

// planExpire deletes an archive whose day has come.
func (s *Server) planExpire(ctx context.Context, j store.Job) ([]jobs.Step, error) {
	e, err := s.transferStore().Export(ctx, j.Subject)
	if err != nil {
		return nil, err
	}
	return []jobs.Step{s.exportStep(j, e.Server, "delete", "Supprimer l'archive du panel", func(ctx context.Context, _ *jobs.Progress) error {
		if !e.Open() {
			return nil
		}
		return s.closeExport(ctx, e, j.By, false)
	})}, nil
}

// measured notes the size and the sum of the archive while it is read.
type measured struct {
	core.Source
	size int64
	sum  string
}

func (m *measured) OpenSnapshot(ctx context.Context, id string) (io.ReadCloser, error) {
	body, err := m.Source.OpenSnapshot(ctx, id)
	if err != nil {
		return nil, err
	}
	sum := sha256.New()
	return &measuring{Reader: io.TeeReader(body, sum), body: body, done: func(n int64) { m.size, m.sum = n, hex.EncodeToString(sum.Sum(nil)) }}, nil
}

type measuring struct {
	io.Reader
	body io.Closer
	n    int64
	done func(size int64)
}

func (m *measuring) Read(b []byte) (int, error) {
	n, err := m.Reader.Read(b)
	if m.n += int64(n); err == io.EOF {
		m.done(m.n)
	}
	return n, err
}

func (m *measuring) Close() error { return m.body.Close() }

func exportable(st core.PlaceState) error {
	switch {
	case st.Busy:
		return transfer.ErrBusy
	case st.Snapshots < 1:
		return errors.New("ce serveur n'a plus de place pour une sauvegarde : augmente sa limite de sauvegardes ou supprimes-en une")
	}
	return nil
}

// --- pages ------------------------------------------------------------------------------

type exportForm struct {
	From    []option
	Ref     string
	Name    string
	State   core.PlaceState
	Plan    bool
	Keeps   []int
	Keep    int
	Problem string
	// CanBases: the databases can be put in the archive. Bases: they are asked for.
	CanBases, Bases bool
}

func (s *Server) exportForm(ctx context.Context, inv *core.Inventory, ref string) exportForm {
	d := exportForm{Ref: ref, Keeps: exportKeeps, From: s.movable(inv, ref)}
	if ref == "" {
		return d
	}
	i := slices.IndexFunc(d.From, func(o option) bool { return o.Selected })
	if i < 0 {
		d.Problem = "Ce serveur n'est plus dans l'inventaire."
		return d
	}
	d.Name = d.From[i].Label
	src, err := s.place(ctx, inv, ref)
	if err == nil {
		d.State, err = src.State(ctx)
	}
	if err == nil {
		err = exportable(d.State)
	}
	switch {
	case errors.Is(err, core.ErrNoPower):
		d.Problem = "Il manque la clé client de ce panel : ajoute-la dans sa configuration."
	case err != nil:
		d.Problem = transferError(err)
	default:
		d.Plan = true
		d.CanBases = d.State.Databases > 0 && takesBases(src)
		d.Bases = d.CanBases
	}
	return d
}

// takesBases: the databases of this server can be written among its files.
func takesBases(src core.Source) bool {
	_, place := src.(core.Place)
	_, list := src.(core.DatabaseSource)
	_, clean := src.(core.FolderRemover)
	return place && list && clean
}

func (s *Server) renderExportForm(w http.ResponseWriter, r *http.Request, status int, d exportForm) {
	_, snap, _ := s.loadInventory(r.Context())
	s.render(w, r, status, "export_new", view{Title: "Exporter un serveur", Nav: "transfers", Snapshot: snap, Back: transfersPath, Crumbs: []crumb{{"Transferts", transfersPath}}, Data: d})
}

func (s *Server) exportNew(w http.ResponseWriter, r *http.Request) {
	inv, _, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), actionTimeout)
	defer cancel()
	s.renderExportForm(w, r, http.StatusOK, s.exportForm(ctx, inv, r.URL.Query().Get("source")))
}

func (s *Server) exportStart(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.detached(r)
	defer cancel()
	inv, _, err := s.loadInventory(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := s.exportForm(ctx, inv, r.PostFormValue("source"))
	if !d.Plan {
		if d.Problem == "" {
			d.Problem = "Choisis un serveur."
		}
		s.renderExportForm(w, r, http.StatusUnprocessableEntity, d)
		return
	}
	e := store.Export{ID: rand.Text()[:20], Server: d.Ref, Name: d.Name, By: viewerOf(r).Name(), CreatedAt: s.Now().UTC(), State: store.ExportMaking}
	if n, _ := strconv.Atoi(r.PostFormValue("keep")); slices.Contains(exportKeeps, n) {
		d.Keep, e.Keep = n, n
	}
	d.Bases = d.CanBases && r.PostFormValue("databases") != ""
	e.WithDatabases = d.Bases
	err = s.audited(ctx, e.By, "export.start", e.Server, "export="+e.ID, func() error {
		if err := s.Jobs.Room(ctx, e.By); err != nil {
			return err
		}
		if err := s.transferStore().AddExport(ctx, e); err != nil {
			return err
		}
		_, _, err := s.Jobs.AddFor(ctx, jobExport, e.ID, e.By)
		return err
	})
	if errors.Is(err, store.ErrConflict) {
		d.Problem = "Ce serveur a déjà une archive : supprime-la d'abord."
		s.renderExportForm(w, r, http.StatusConflict, d)
		return
	}
	if s.tooMany(w, r, err) {
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, exportURL(e.ID), http.StatusSeeOther)
}

type exportRow struct {
	store.Export
	Job *jobRow
}

// CanDelete: nothing is working on it.
func (r exportRow) CanDelete() bool { return r.Open() && (r.Job == nil || !r.Job.Open()) }

func (s *Server) findExport(w http.ResponseWriter, r *http.Request) (exportRow, bool) {
	e, err := s.transferStore().Export(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return exportRow{}, false
	}
	row := exportRow{Export: e}
	if err == nil {
		row.Job, err = s.jobOf(r.Context(), e.ID, viewerOf(r), jobExport)
	}
	if err != nil {
		s.fail(w, r, err)
		return row, false
	}
	return row, true
}

func (s *Server) exportPage(w http.ResponseWriter, r *http.Request) {
	row, ok := s.findExport(w, r)
	if !ok {
		return
	}
	if row.Job != nil && row.Job.Open() {
		w.Header().Set("Refresh", "5")
	}
	_, snap, _ := s.loadInventory(r.Context())
	s.render(w, r, http.StatusOK, "export", view{Title: "Export d'un serveur", Nav: "transfers", Snapshot: snap, Back: transfersPath, Crumbs: []crumb{{"Transferts", transfersPath}}, Data: row})
}

func (s *Server) exportSource(ctx context.Context, e store.Export) (core.Source, error) {
	inv, _, err := s.loadInventory(ctx)
	if err != nil {
		return nil, err
	}
	return s.place(ctx, inv, e.Server)
}

func (s *Server) exportDownload(w http.ResponseWriter, r *http.Request) {
	row, ok := s.findExport(w, r)
	if !ok {
		return
	}
	if row.State != store.ExportReady {
		s.notFound(w, r)
		return
	}
	sorry := func(err error) {
		s.notify(r, &flash{Tone: "error", Title: transferError(err)})
		http.Redirect(w, r, exportURL(row.ID), http.StatusSeeOther)
	}
	src, err := s.exportSource(r.Context(), row.Export)
	if err != nil {
		sorry(err)
		return
	}
	// The body follows the context of the request: gone with the visitor.
	file := &archiveFile{size: row.Size, open: func() (io.ReadCloser, error) { return src.OpenSnapshot(r.Context(), row.Snapshot) }}
	if err := file.reopen(); err != nil { // before anything is answered
		sorry(err)
		return
	}
	defer file.Close()
	if err := s.audited(r.Context(), viewerOf(r).Name(), "export.download", row.Server, "export="+row.ID, func() error { return nil }); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(exportTime)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		s.Logf("web: %v", err)
	}
	h := w.Header()
	h.Set("Content-Type", "application/gzip")
	h.Set("Content-Disposition", `attachment; filename="`+exportFile(row.Export)+`"`)
	if row.Size > 0 { // a download that was cut goes on where it stopped
		h.Set("ETag", `"`+row.Sum+`"`)
		http.ServeContent(w, r, "", time.Time{}, file)
		if file.err != nil {
			s.Logf("web: export %s : %v", row.ID, file.err)
			panic(http.ErrAbortHandler)
		}
		return
	}
	if _, err := io.Copy(w, file.body); err != nil {
		s.Logf("web: export %s : %v", row.ID, err)
		panic(http.ErrAbortHandler) // the browser must see that a part is missing
	}
}

// archiveFile lets http.ServeContent start anywhere in an archive that can
// only be read from its beginning: what comes before is read and dropped.
type archiveFile struct {
	open func() (io.ReadCloser, error)
	size int64
	body io.ReadCloser
	at   int64 // where body is
	want int64 // where the next Read starts
	err  error // of a Read, which ServeContent keeps for itself
}

func (f *archiveFile) reopen() (err error) {
	f.Close()
	f.body, err = f.open()
	f.at = 0
	return err
}

func (f *archiveFile) Close() {
	if f.body != nil {
		f.body.Close()
		f.body = nil
	}
}

func (f *archiveFile) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += f.want
	case io.SeekEnd:
		offset += f.size
	}
	if offset < 0 {
		return 0, errors.New("before the start of the archive")
	}
	f.want = offset
	return offset, nil
}

func (f *archiveFile) Read(b []byte) (n int, err error) {
	if f.want >= f.size {
		return 0, io.EOF
	}
	defer func() {
		if err == io.EOF && f.want < f.size {
			err = io.ErrUnexpectedEOF
		}
		if err != nil && err != io.EOF {
			f.err = err
		}
	}()
	if f.want < f.at || f.body == nil {
		if err := f.reopen(); err != nil {
			return 0, err
		}
	}
	if skip := f.want - f.at; skip > 0 {
		n, err := io.CopyN(io.Discard, f.body, skip)
		if f.at += n; err != nil {
			return 0, err
		}
	}
	n, err = f.body.Read(b)
	f.at += int64(n)
	f.want = f.at
	return n, err
}

// exportFile names the archive after the server, without what a file name
// or a header does not take.
func exportFile(e store.Export) string {
	name, _, _ := strings.Cut(e.Name, " · ")
	name = strings.Trim(strings.Map(func(c rune) rune {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			return c
		}
		return '-'
	}, name), "-")
	return firstNonEmpty(name[:min(60, len(name))], "serveur") + "-" + e.CreatedAt.Format("2006-01-02") + ".tar.gz"
}

func (s *Server) exportDelete(w http.ResponseWriter, r *http.Request) {
	row, ok := s.findExport(w, r)
	if !ok {
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	by := viewerOf(r).Name()
	f := &flash{Tone: "ok", Title: "Archive supprimée du panel. Le serveur n'a pas été touché."}
	if !row.CanDelete() {
		f = &flash{Tone: "warn", Title: "Cet export a changé entre-temps : voici où il en est."}
	} else {
		err := s.audited(ctx, by, "export.delete", row.Server, "export="+row.ID, func() error {
			return s.closeExport(ctx, row.Export, by, r.PostFormValue("anyway") != "")
		})
		if err != nil {
			f = &flash{Tone: "error", Title: "L'archive n'a pas été supprimée.", Lines: []string{transferError(err)}}
		} else {
			s.forgetExpiry(ctx, row.ID, by)
		}
	}
	s.notify(r, f)
	http.Redirect(w, r, exportURL(row.ID), http.StatusSeeOther)
}

// closeExport deletes the archive, then notes it. anyway: even if its panel
// cannot do it.
func (s *Server) closeExport(ctx context.Context, e store.Export, by string, anyway bool) error {
	if e.Snapshot != "" || e.Folder != "" {
		if err := s.dropExport(ctx, e); err != nil && !anyway {
			return err
		}
	}
	now := s.Now().UTC()
	e.State, e.DeletedBy, e.DeletedAt = store.ExportDeleted, by, &now
	_, err := s.transferStore().SaveExport(ctx, e)
	return err
}

// forgetExpiry takes back the deletion that was planned: it has nothing left
// to do.
func (s *Server) forgetExpiry(ctx context.Context, id, by string) {
	open, err := s.Jobs.Store.OpenJobs(ctx)
	for _, j := range open {
		if j.Kind == jobExpire && j.Subject == id {
			err = errors.Join(err, s.Jobs.Store.CancelJob(ctx, j.ID, by, s.Now().UTC()))
		}
	}
	if err != nil {
		s.Logf("web: export %s : %v", id, err) // it will find the archive deleted
	}
}

// dropExport deletes the archive on the panel, and what an export that was cut
// left on the server.
func (s *Server) dropExport(ctx context.Context, e store.Export) error {
	src, err := s.exportSource(ctx, e)
	if err != nil {
		return err
	}
	if e.Folder != "" {
		if err := removeBases(ctx, src, e); err != nil {
			return err
		}
	}
	if e.Snapshot == "" {
		return nil
	}
	ok, err := src.HasSnapshot(ctx, e.Snapshot)
	if err != nil || !ok {
		return err
	}
	return src.DeleteSnapshot(ctx, e.Snapshot)
}
