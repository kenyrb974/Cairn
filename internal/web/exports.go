package web

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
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
	// exportTime is for one download: a big server on a slow line.
	exportTime = 12 * time.Hour
)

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
	save := func(ctx context.Context) error {
		// What was just made on a panel must not be forgotten.
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		saved, err := s.transferStore().SaveExport(c, e)
		if err == nil {
			e = saved
		}
		return err
	}
	step := func(key, label string, fn func(ctx context.Context, p *jobs.Progress) error) jobs.Step {
		return jobs.Step{Key: key, Label: label, Required: true, Alone: true, Timeout: transferStep, Run: func(ctx context.Context, p *jobs.Progress) error {
			err := fn(ctx, p)
			if err != nil && ctx.Err() == nil {
				err = errors.New(transferError(err))
				s.Alerts.ActionFailed(ctx, j.By, j.Kind, e.Server, err.Error())
			}
			return err
		}}
	}
	return []jobs.Step{
		step("archive", "Faire l'archive sur le panel", func(ctx context.Context, p *jobs.Progress) error {
			if e.Snapshot != "" {
				if ok, err := src.HasSnapshot(ctx, e.Snapshot); err != nil || ok {
					return err
				}
			}
			st, err := src.State(ctx)
			if err != nil {
				return err
			}
			if err := exportable(st); err != nil {
				return err
			}
			if e.Snapshot, err = src.Snapshot(ctx, "Cairn : export "+e.ID[:6]); err != nil {
				return err
			}
			e.Databases = st.Databases
			return save(ctx)
		}),
		step("read", "Relire toute l'archive (Mo)", func(ctx context.Context, p *jobs.Progress) error {
			got, err := transfer.Read(ctx, src, e.Snapshot, func(n int64) { p.Set(int(n/mega), 0) })
			if err != nil {
				return err
			}
			if len(got) == 0 {
				return errors.New("l'archive ne contient aucun fichier")
			}
			e.Files, e.Bytes, e.State = len(got), got.Bytes(), store.ExportReady
			p.Note(fmt.Sprintf("%d fichier(s), %s", e.Files, transfer.Size(e.Bytes)))
			return save(ctx)
		}),
	}, nil
}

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
	Problem string
}

func (s *Server) exportForm(ctx context.Context, inv *core.Inventory, ref string) exportForm {
	d := exportForm{Ref: ref, From: s.movable(inv, ref)}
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
	}
	return d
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
	body, err := src.OpenSnapshot(r.Context(), row.Snapshot)
	if err != nil {
		sorry(err)
		return
	}
	defer body.Close()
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
	if _, err := io.Copy(w, body); err != nil {
		s.Logf("web: export %s : %v", row.ID, err)
		panic(http.ErrAbortHandler) // the browser must see that a part is missing
	}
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
			e := row.Export
			if e.Snapshot != "" {
				if err := s.dropExport(ctx, e); err != nil && r.PostFormValue("anyway") == "" {
					return err
				}
			}
			now := s.Now().UTC()
			e.State, e.DeletedBy, e.DeletedAt = store.ExportDeleted, by, &now
			_, err := s.transferStore().SaveExport(ctx, e)
			return err
		})
		if err != nil {
			f = &flash{Tone: "error", Title: "L'archive n'a pas été supprimée.", Lines: []string{transferError(err)}}
		}
	}
	s.notify(r, f)
	http.Redirect(w, r, exportURL(row.ID), http.StatusSeeOther)
}

// dropExport deletes the archive on the panel, if it is still there.
func (s *Server) dropExport(ctx context.Context, e store.Export) error {
	src, err := s.exportSource(ctx, e)
	if err != nil {
		return err
	}
	ok, err := src.HasSnapshot(ctx, e.Snapshot)
	if err != nil || !ok {
		return err
	}
	return src.DeleteSnapshot(ctx, e.Snapshot)
}
