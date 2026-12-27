package web

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"

	"github.com/kenyrb974/cairn/internal/brand"
	"github.com/kenyrb974/cairn/internal/distribution"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// Appearance: the name, the colour and the logos, and the distribution
// they can be exported to.

const appearancePath = settingsHome + "/apparence"

func (s *Server) appearanceRoutes(mux *http.ServeMux) {
	const p = store.PermSettings
	mux.HandleFunc("GET "+appearancePath, s.space(p, s.appearance))
	mux.HandleFunc("POST "+appearancePath, s.writerUpTo(3*brand.MaxImage+maxFormBytes, p, s.appearanceSave))
	mux.HandleFunc("GET "+appearancePath+"/distribution.zip", s.space(p, s.distributionExport))
}

type appearanceData struct {
	Error string
	Set   brand.Brand // of the console
	Color string      // shown in the picker
	Name  string      // shown when none is set
	Dist  *distribution.Distribution
	Exts  []distExtension
}

type distExtension struct{ ID, State, Tone string }

func (s *Server) brandStore() (brand.Store, bool) {
	bs, ok := s.Store.(brand.Store)
	return bs, ok
}

func (s *Server) appearance(w http.ResponseWriter, r *http.Request) {
	bs, ok := s.brandStore()
	if !ok {
		s.notFound(w, r)
		return
	}
	set, err := bs.Brand(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.showAppearance(w, r, http.StatusOK, set, "")
}

// cairnColor is the light accent of cairn.css.
const cairnColor = "#1d5a72"

func (s *Server) showAppearance(w http.ResponseWriter, r *http.Request, code int, set brand.Brand, problem string) {
	base := s.Distribution.Look()
	d := appearanceData{Error: problem, Set: set, Dist: s.Distribution, Name: cmp.Or(base.Name, brand.DefaultName),
		Color: cmp.Or(set.Color, base.Color, cairnColor)}
	if d.Dist != nil {
		d.Exts = s.distExtensions(r.Context())
	}
	s.render(w, r, code, "appearance", s.settingsView(r, "Apparence", d))
}

func (s *Server) distExtensions(ctx context.Context) []distExtension {
	es, ok := s.Store.(store.ExtensionStore)
	if !ok {
		return nil
	}
	var out []distExtension
	for _, x := range s.Distribution.Extensions {
		e, err := es.ExtensionByID(ctx, x.ID)
		row := distExtension{ID: x.ID, State: "Installée", Tone: "ok"}
		switch {
		case errors.Is(err, store.ErrNotFound):
			row.State, row.Tone = "Non installée : le détail est dans le journal du serveur cairn web", "bad"
		case err != nil:
			row.State, row.Tone = "Illisible", "bad"
		case e.GrantedAt.IsZero() || e.Pending != "":
			row.State, row.Tone = "À approuver", "warn"
		case !e.Enabled:
			row.State, row.Tone = "Désactivée", "muted"
		}
		out = append(out, row)
	}
	return out
}

func (s *Server) appearanceSave(w http.ResponseWriter, r *http.Request) {
	bs, ok := s.brandStore()
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	set, err := bs.Brand(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	set.Name, set.Color = r.PostFormValue("name"), ""
	if r.PostFormValue("own_color") != "" {
		set.Color = r.PostFormValue("color")
	}
	for field, to := range map[string]**brand.Image{"logo": &set.Logo, "logo_dark": &set.LogoDark, "icon": &set.Icon} {
		if r.PostFormValue("no_"+field) != "" {
			*to = nil
		}
		img, ferr := uploadedImage(r, field)
		if ferr != nil {
			err = ferr
		} else if img != nil {
			*to = img
		}
	}
	if err == nil {
		err = set.Validate()
	}
	if err != nil {
		var known brand.UserError
		if !errors.As(err, &known) {
			known = brand.ErrImage
		}
		s.showAppearance(w, r, http.StatusUnprocessableEntity, set, known.Error())
		return
	}
	err = s.audited(ctx, viewerOf(r).Name(), "settings.brand", "setting:brand", fmt.Sprintf("nom %q, couleur %q, logo=%t", set.Name, set.Color, set.Logo != nil),
		func() error { return bs.SaveBrand(ctx, set) })
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.Brand.Forget()
	s.notify(r, &flash{Tone: "ok", Title: "Apparence enregistrée.", Lines: []string{"L'espace client la reprend en moins d'une minute."}})
	http.Redirect(w, r, appearancePath, http.StatusSeeOther)
}

// uploadedImage is nil when no file was chosen.
func uploadedImage(r *http.Request, field string) (*brand.Image, error) {
	f, _, err := r.FormFile(field)
	if errors.Is(err, http.ErrMissingFile) || errors.Is(err, http.ErrNotMultipart) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, brand.MaxImage+1))
	if err != nil {
		return nil, err
	}
	return brand.NewImage(raw)
}

// distributionExport gives the look in force and the default tasks as the
// files of a distribution. It holds no secret, no system and no customer.
func (s *Server) distributionExport(w http.ResponseWriter, r *http.Request) {
	def := distribution.Defaults{Lang: s.lang(), TimeZone: s.Loc.String()}
	if m := s.menu(); len(m.Hidden)+len(m.Links) > 0 {
		def.Menu = &m
	}
	if ts, ok := s.portalStore(); ok {
		set, err := ts.PortalSettings(r.Context())
		if err != nil {
			s.fail(w, r, err)
			return
		}
		set = set.With(s.Distribution.Portal())
		if p := (tenant.Defaults{Theme: set.Theme, Themes: set.Themes, Mode: set.Mode, Links: set.Links, Letters: set.Letters}); p.Theme+p.Mode != "" || len(p.Links)+len(p.Themes)+len(p.Letters) > 0 {
			def.Portal = &p
		}
	}
	if s.Settings != nil {
		def.Catalogues = s.catalogueList()
		var err error
		if def.Tasks, err = distribution.DefaultTasks(s.Settings.State().Tasks); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	files, err := distribution.Scaffold(s.Brand.Current(), def, s.Version)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		f, err := z.Create(name)
		if err == nil {
			_, err = f.Write(files[name])
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if err := z.Close(); err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="distribution.zip"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Write(buf.Bytes())
}
