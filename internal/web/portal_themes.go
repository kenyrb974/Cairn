package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"

	"github.com/kenyrb974/cairn/internal/brand"
	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// Themes added to the customer portal: from a file, or from an extension.
// They are copied into the settings of the portal, which reads nothing of the
// extensions: switching one off does not change what customers see.

const themesPath = "/systeme/espace-client/themes"

// maxTheme leaves room for the rest of the form around the file.
const maxTheme = brand.MaxThemeFile + maxFormBytes

func (s *Server) portalThemeRoutes(mux *http.ServeMux) {
	const p = store.PermUsers
	mux.HandleFunc("GET "+themesPath+"/{id}", s.space(p, s.themeFile))
	mux.HandleFunc("POST "+themesPath, s.writerUpTo(maxTheme, p, s.themeUpload))
	mux.HandleFunc("POST "+themesPath+"/extension", s.writer(p, s.themeTake))
	mux.HandleFunc("POST "+themesPath+"/{id}/retirer", s.writer(p, s.themeRemove))
}

// themeOffer is a theme an extension brings, not added yet or changed since.
type themeOffer struct {
	brand.ThemeFile
	From, FromName string
	Known          bool // one with the same id is there
	Day, Dark      brand.Swatch
}

func (s *Server) themeOffers(ctx context.Context, have []brand.ThemeFile) ([]themeOffer, error) {
	es, ok := s.Store.(store.ExtensionStore)
	if !ok {
		return nil, nil
	}
	list, err := es.Extensions(ctx)
	if err != nil {
		return nil, err
	}
	var out []themeOffer
	for _, e := range list {
		m, err := extension.ManifestOf(e, e.Version)
		if err != nil || !e.Enabled || e.RevokedAt != nil {
			continue
		}
		for _, t := range m.Themes {
			if slices.Contains(have, t) {
				continue
			}
			o := themeOffer{ThemeFile: t, From: e.ID, FromName: m.Name, Known: slices.ContainsFunc(have, func(h brand.ThemeFile) bool { return h.ID == t.ID })}
			o.Day, o.Dark = t.Theme().Swatches(s.Brand.Current().Color)
			out = append(out, o)
		}
	}
	return out, nil
}

// themeFile gives a theme as a file, to change it or to take it elsewhere.
func (s *Server) themeFile(w http.ResponseWriter, r *http.Request) {
	ts, ok := s.portalStore()
	if !ok {
		s.notFound(w, r)
		return
	}
	set, err := ts.PortalSettings(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	id := r.PathValue("id")
	themes := set.With(s.Distribution.Portal()).Themes
	var f brand.ThemeFile
	if i := slices.IndexFunc(themes, func(t brand.ThemeFile) bool { return t.ID == id }); i >= 0 {
		f = themes[i]
	} else if f, ok = brand.ThemeOf(id).File(); !ok {
		s.notFound(w, r)
		return
	}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="theme-%s.json"`, f.ID))
	w.Header().Set("Cache-Control", "no-store")
	w.Write(append(raw, '\n'))
}

var errNoTheme = errors.New("Choisis d'abord un fichier.")

func (s *Server) refuseTheme(w http.ResponseWriter, r *http.Request, err error) {
	s.renderPortal(w, r, http.StatusUnprocessableEntity, func(d *portalData) { d.ThemeError = err.Error() })
}

// themeUpload adds the theme of a file.
func (s *Server) themeUpload(w http.ResponseWriter, r *http.Request) {
	up, _, err := r.FormFile("file")
	if err != nil {
		s.refuseTheme(w, r, errNoTheme)
		return
	}
	defer up.Close()
	raw, err := io.ReadAll(io.LimitReader(up, brand.MaxThemeFile+1))
	if err != nil {
		s.refuseTheme(w, r, errNoTheme)
		return
	}
	f, err := brand.ParseThemeFile(raw)
	if err != nil {
		s.refuseTheme(w, r, err)
		return
	}
	s.addTheme(w, r, f, "fichier")
}

// themeTake adds the theme an extension offers.
func (s *Server) themeTake(w http.ResponseWriter, r *http.Request) {
	offers, err := s.themeOffers(r.Context(), nil)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	i := slices.IndexFunc(offers, func(o themeOffer) bool {
		return o.From == r.PostFormValue("extension") && o.ID == r.PostFormValue("theme")
	})
	if i < 0 {
		s.refuseTheme(w, r, errors.New("Cette extension ne propose plus ce thème."))
		return
	}
	s.addTheme(w, r, offers[i].ThemeFile, offers[i].From)
}

func (s *Server) addTheme(w http.ResponseWriter, r *http.Request, f brand.ThemeFile, origin string) {
	s.changeThemes(w, r, "portal.theme.add", f.ID+", "+origin, "Thème ajouté. Choisis-le plus haut pour l'utiliser.", func(set *tenant.Settings) error {
		if i := slices.IndexFunc(set.Themes, func(t brand.ThemeFile) bool { return t.ID == f.ID }); i >= 0 {
			set.Themes[i] = f
		} else {
			set.Themes = append(set.Themes, f)
		}
		_, err := brand.CleanThemes(set.Themes)
		return err
	})
}

func (s *Server) themeRemove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	dist := s.Distribution.Portal()
	s.changeThemes(w, r, "portal.theme.remove", id, "Thème retiré.", func(set *tenant.Settings) error {
		set.Themes = slices.DeleteFunc(set.Themes, func(t brand.ThemeFile) bool { return t.ID == id })
		if after := set.With(dist); after.Theme == id && brand.ThemeOf(id, after.Themes...).ID != id {
			return errors.New("Ce thème est utilisé : choisis-en d'abord un autre.")
		}
		return nil
	})
}

// changeThemes saves the themes once change accepted them.
func (s *Server) changeThemes(w http.ResponseWriter, r *http.Request, action, detail, done string, change func(*tenant.Settings) error) {
	ctx, cancel := s.detached(r)
	defer cancel()
	ts, ok := s.portalStore()
	if !ok {
		s.notFound(w, r)
		return
	}
	set, err := ts.PortalSettings(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	set.Themes = slices.Clone(set.Themes)
	if err := change(&set); err != nil {
		s.refuseTheme(w, r, err)
		return
	}
	if err := s.audited(ctx, viewerOf(r).Name(), action, "portal", detail, func() error { return ts.SavePortalSettings(ctx, set) }); err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: done})
	http.Redirect(w, r, "/systeme/espace-client#themes", http.StatusSeeOther)
}
