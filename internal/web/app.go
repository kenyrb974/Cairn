package web

import (
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"slices"
	"strconv"

	"github.com/kenyrb974/cairn/internal/brand"
)

// The console on the home screen of a phone: a manifest and icons are enough,
// so it still runs no script for that. Nothing is kept on the phone.

const (
	manifestPath = "/app.webmanifest"
	appIconPath  = "/app/icone/"
)

func (s *Server) appColors(mode string) (background, accent string) {
	return brand.Themes[0].AppColors(mode, s.Brand.Current().Color)
}

func (s *Server) appIconURL(size string) string {
	return appIconPath + size + "?v=" + s.Brand.AppIconMark(s.appColors(brand.ModeDark))
}

// appHead is what the pages say to phones. The manifest is asked for with the
// cookies: a console behind an access proxy refuses it otherwise.
func (s *Server) appHead() template.HTML {
	day, night := brand.Themes[0].Swatches(s.Brand.Current().Color)
	name := template.HTMLEscapeString(s.Brand.Name())
	return template.HTML(fmt.Sprintf(`<link rel="manifest" href="%s" crossorigin="use-credentials">
<link rel="apple-touch-icon" href="%s">
<meta name="apple-mobile-web-app-capable" content="yes">
<meta name="mobile-web-app-capable" content="yes">
<meta name="apple-mobile-web-app-title" content="%s">
<meta name="theme-color" content="%s" media="(prefers-color-scheme: light)">
<meta name="theme-color" content="%s" media="(prefers-color-scheme: dark)">`,
		manifestPath, s.appIconURL("180"), name, template.HTMLEscapeString(day.Rail), template.HTMLEscapeString(night.Rail)))
}

// manifest is public, like the sign-in page: it says no more than that page.
func (s *Server) manifest(w http.ResponseWriter, r *http.Request) {
	background, _ := s.appColors(brand.ModeDark)
	home := mountOf(r) // a console under /admin is an application of its own
	icons := []map[string]string{}
	for _, n := range brand.AppIconSizes {
		if n < 192 {
			continue
		}
		size := strconv.Itoa(n)
		for _, purpose := range []string{"any", "maskable"} {
			icons = append(icons, map[string]string{"src": home + s.appIconURL(size), "sizes": size + "x" + size, "type": brand.PNG, "purpose": purpose})
		}
	}
	name := s.Brand.Name()
	w.Header().Set("Content-Type", "application/manifest+json")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Add("Vary", "Cookie")
	json.NewEncoder(w).Encode(map[string]any{"id": home + "/", "name": name, "short_name": name, "lang": s.langOf(r), "start_url": home + "/", "scope": home + "/",
		"display": "standalone", "background_color": background, "theme_color": background, "icons": icons})
}

func (s *Server) appIcon(w http.ResponseWriter, r *http.Request) {
	size, _ := strconv.Atoi(r.PathValue("size"))
	if !slices.Contains(brand.AppIconSizes, size) {
		http.NotFound(w, r)
		return
	}
	background, accent := s.appColors(brand.ModeDark)
	data, err := s.Brand.AppIcon(size, background, accent)
	if err != nil {
		s.Logf("web: icon: %v", err)
		http.Error(w, "icon unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", brand.PNG)
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Write(data)
}
