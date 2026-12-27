package portal

import (
	"cmp"
	"io"
	"net/http"
	"slices"
	"time"

	branding "github.com/kenyrb974/cairn/internal/brand"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/webkit"
)

// The hoster chooses a theme (package brand) and whether the portal starts
// light, dark or like the device. A customer may choose otherwise for theirs.

const (
	modeCookie  = "cairn_affichage"
	themePrefix = "/theme/"
)

// look is what a page needs to be dressed.
type look struct {
	Mode     string   // one of branding.Modes
	ThemeURL string   // "" when cairn.css is enough
	App      *appHead // nil when the portal is not offered as an application
}

// allow lets the pages run the scripts of the application, and only those.
func (l look) allow(w http.ResponseWriter) {
	if l.App != nil {
		w.Header().Set("Content-Security-Policy", policy+"; script-src 'self'; worker-src 'self'; manifest-src 'self'")
	}
}

func (s *Server) look(r *http.Request, set tenant.Settings) look {
	mode := cmp.Or(set.Mode, branding.ModeAuto)
	if c, err := r.Cookie(modeCookie); err == nil && slices.Contains(branding.Modes, c.Value) {
		mode = c.Value
	}
	theme, l := branding.ThemeOf(set.Theme, set.Themes...), look{Mode: mode}
	l.App = s.appHead(set, theme, mode)
	if mode != branding.ModeAuto || theme.ID != branding.Themes[0].ID {
		// The mark makes browsers take the new sheet after a change.
		l.ThemeURL = themePrefix + theme.ID + "/" + mode + "?v=" + tenant.Hash(s.Version + theme.CSS(mode, s.Brand.Current().Color))[:12]
	}
	return l
}

type modeChoice struct{ ID, Label string }

// Modes a customer may choose from.
func (look) Modes() []modeChoice {
	return []modeChoice{{branding.ModeAuto, "Automatique"}, {branding.ModeLight, "Clair"}, {branding.ModeDark, "Sombre"}}
}

func (s *Server) setMode(w http.ResponseWriter, r *http.Request) {
	mode := r.PathValue("mode")
	if !slices.Contains(branding.Modes, mode) {
		http.NotFound(w, r)
		return
	}
	http.SetCookie(w, s.cookie(r, modeCookie, mode, 365*24*time.Hour))
	http.Redirect(w, r, webkit.LocalPath(r.URL.Query().Get("next")), http.StatusSeeOther)
}

func (s *Server) themeCSS(w http.ResponseWriter, r *http.Request) {
	theme, mode := branding.ThemeOf(r.PathValue("theme")), r.PathValue("mode")
	if theme.ID != r.PathValue("theme") {
		set, err := s.Store.PortalSettings(r.Context())
		if err != nil {
			w.Header().Set("Cache-Control", "no-store")
			s.Logf("portal: theme: %v", err)
			http.Error(w, "store unavailable", http.StatusServiceUnavailable)
			return
		}
		theme = branding.ThemeOf(r.PathValue("theme"), set.With(s.Defaults).Themes...)
	}
	if theme.ID != r.PathValue("theme") || !slices.Contains(branding.Modes, mode) {
		w.Header().Set("Cache-Control", "no-store")
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	io.WriteString(w, theme.CSS(mode, s.Brand.Current().Color))
}
