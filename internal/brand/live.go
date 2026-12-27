package brand

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"html/template"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Store keeps the brand set in the console. The portal reads it too.
type Store interface {
	Brand(ctx context.Context) (Brand, error) // empty when never set
	SaveBrand(ctx context.Context, b Brand) error
}

// Prefix is where Handler is served.
const Prefix = "/marque/"

const (
	// refreshEvery bounds how long another process shows the old brand.
	refreshEvery = 15 * time.Second
	readTimeout  = 3 * time.Second
)

// Live is the brand in force. A nil Live is Cairn itself.
type Live struct {
	Base  Brand // of the distribution
	Store Store // nil: only Base
	Logf  func(format string, args ...any)

	mu    sync.Mutex
	view  *view
	until time.Time

	drawing sync.Mutex // for drawn
	drawn   map[string][]byte
}

type view struct {
	Brand
	files map[string]file
	urls  map[string]string
}

type file struct {
	mime string
	data []byte
	at   time.Time
}

// names of the files served.
const (
	fileLogo     = "logo"
	fileLogoDark = "logo-sombre"
	fileIcon     = "icone"
	fileCSS      = "couleurs.css"
	fileFonts    = "polices.css"
)

func newView(b Brand) *view {
	v := &view{Brand: b, files: map[string]file{}, urls: map[string]string{}}
	add := func(name, mime string, data []byte) {
		sum := sha256.Sum256(data)
		v.files[name] = file{mime: mime, data: data}
		v.urls[name] = Prefix + name + "?v=" + hex.EncodeToString(sum[:6])
	}
	for name, i := range map[string]*Image{fileLogo: b.Logo, fileLogoDark: b.LogoDark, fileIcon: b.Icon} {
		if i != nil {
			add(name, i.Type, i.Data)
		}
	}
	if b.Icon == nil && b.Logo != nil {
		add(fileIcon, b.Logo.Type, b.Logo.Data)
	}
	if b.Color != "" {
		add(fileCSS, "text/css; charset=utf-8", []byte(stylesheet(b.Color)))
	}
	if !b.Fonts.empty() {
		for _, x := range b.Fonts.families() {
			for i, f := range x.fonts {
				add(fontFile(x.name, i), "font/woff2", f.Data)
			}
		}
		add(fileFonts, "text/css; charset=utf-8", []byte(b.Fonts.stylesheet(func(name string) string { return v.urls[name] })))
	}
	return v
}

var plain = newView(Brand{})

// current never fails: a page is not refused for its colours.
func (l *Live) current() *view {
	if l == nil {
		return plain
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.view != nil && (l.Store == nil || time.Now().Before(l.until)) {
		return l.view
	}
	var set Brand
	if l.Store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		defer cancel()
		var err error
		if set, err = l.Store.Brand(ctx); err != nil {
			if l.Logf != nil {
				l.Logf("apparence illisible : %v", err)
			}
			if l.view == nil {
				l.view = newView(l.Base)
			}
			l.until = time.Now().Add(refreshEvery)
			return l.view
		}
	}
	l.view, l.until = newView(set.Over(l.Base)), time.Now().Add(refreshEvery)
	return l.view
}

// Forget makes the next page read the brand again.
func (l *Live) Forget() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.until = time.Time{}
}

// Current is the brand in force.
func (l *Live) Current() Brand { return l.current().Brand }

// Name is that of the console.
func (l *Live) Name() string {
	if n := l.current().Name; n != "" {
		return n
	}
	return DefaultName
}

// Funcs are for the templates of the console, the status page and the
// portal.
func (l *Live) Funcs() template.FuncMap {
	return template.FuncMap{
		"brandName": l.Name,
		// brandHead goes after cairn.css.
		"brandHead": func() template.HTML {
			v := l.current()
			icon := `<link rel="icon" href="/static/favicon.svg" type="` + SVG + `">`
			if u := v.urls[fileIcon]; u != "" {
				icon = `<link rel="icon" href="` + u + `" type="` + v.files[fileIcon].mime + `">`
			}
			for _, css := range []string{fileCSS, fileFonts} {
				if u := v.urls[css]; u != "" {
					icon = `<link rel="stylesheet" href="` + u + `">` + "\n" + icon
				}
			}
			return template.HTML(icon) // fixed names, a hash and a known type
		},
		"brandMark": func() template.HTML { return l.Mark(ModeAuto) },
	}
}

// Mark is the logo for a page that follows the device, or is always light or
// always dark.
func (l *Live) Mark(mode string) template.HTML {
	v := l.current()
	logo, dark := v.urls[fileLogo], v.urls[fileLogoDark]
	if logo == "" {
		return cairnMark
	}
	if dark != "" && mode == ModeDark {
		logo = dark
	}
	img := `<img class="brand-logo" src="` + logo + `" alt="">`
	if dark != "" && mode != ModeDark && mode != ModeLight {
		img = `<picture><source srcset="` + dark + `" media="(prefers-color-scheme: dark)">` + img + `</picture>`
	}
	return template.HTML(img)
}

const cairnMark template.HTML = `<svg class="brand-mark" viewBox="0 0 32 32" aria-hidden="true"><ellipse cx="16" cy="25" rx="11" ry="4.5"/><ellipse cx="16" cy="16.5" rx="8" ry="3.8"/><ellipse cx="16" cy="9" rx="5" ry="3"/></svg>`

// Handler serves the images, the fonts and the colours. They are public: the sign-in
// page shows them.
func (l *Live) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, ok := l.current().files[strings.TrimPrefix(r.URL.Path, Prefix)]
		if !ok {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Type", f.mime)
		h.Set("Cache-Control", "public, max-age=3600")
		// An SVG opened by its own address is a document of this site: it
		// gets no script, no form, no origin.
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
		http.ServeContent(w, r, "", f.at, bytes.NewReader(f.data))
	})
}
