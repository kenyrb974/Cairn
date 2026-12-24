package brand

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
)

const logo = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect width="10" height="10"/></svg>`

func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestValidate(t *testing.T) {
	ok := Brand{Name: "  Étoile & Cie ", Color: "#AABBCC", Logo: &Image{Type: SVG, Data: []byte(logo)}}
	if err := ok.Validate(); err != nil || ok.Name != "Étoile & Cie" || ok.Color != "#aabbcc" {
		t.Fatalf("%+v: %v", ok, err)
	}
	for name, b := range map[string]Brand{
		"long name": {Name: strings.Repeat("é", 41)}, "colon": {Name: "a:b"}, "two lines": {Name: "a\nb"}, "hidden": {Name: "a\u202eb"},
		"color word": {Color: "red"}, "css": {Color: "#fff;}body{"}, "short color": {Color: "#fff"},
		"wrong type": {Logo: &Image{Type: PNG, Data: []byte(logo)}},
	} {
		if err := b.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestNewImage(t *testing.T) {
	if i, err := NewImage(pngOf(t, 20, 10)); err != nil || i.Type != PNG {
		t.Errorf("png: %v", err)
	}
	if i, err := NewImage([]byte(`<?xml version="1.0"?>` + logo)); err != nil || i.Type != SVG {
		t.Errorf("svg: %v", err)
	}
	for name, data := range map[string][]byte{
		"empty": nil, "too wide": pngOf(t, 2049, 1), "too heavy": []byte("<svg>" + strings.Repeat(" ", MaxImage) + "</svg>"),
		"html": []byte("<html></html>"), "text": []byte("hello"), "cut": []byte("<svg><g></svg>"),
		"script":  []byte(`<svg><script>alert(1)</script></svg>`),
		"handler": []byte(`<svg onload="alert(1)"/>`),
		"foreign": []byte(`<svg><foreignObject/></svg>`),
		"dtd":     []byte(`<!DOCTYPE svg [<!ENTITY a "b">]><svg/>`),
	} {
		if _, err := NewImage(data); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Whatever the colour, links and buttons stay readable in both themes.
func TestPaletteIsReadable(t *testing.T) {
	for r := 0; r <= 255; r += 51 {
		for g := 0; g <= 255; g += 51 {
			for b := 0; b <= 255; b += 51 {
				c := rgb{float64(r), float64(g), float64(b)}
				for name, th := range map[string]theme{"dark": dark, "light": light} {
					p := th.palette(c)
					for _, bg := range th.behind {
						if got := contrast(p.accent, bg); got < minContrast {
							t.Errorf("%s %s: accent %s on %s: %.2f", name, c, p.accent, bg, got)
						}
					}
					for _, bg := range []rgb{p.accent, p.hover} {
						if got := contrast(p.text, bg); got < minContrast {
							t.Errorf("%s %s: text %s on %s: %.2f", name, c, p.text, bg, got)
						}
					}
				}
			}
		}
	}
	if p := light.palette(parseHex("#1d5a72")); p.accent != parseHex("#1d5a72") {
		t.Errorf("a readable colour was changed: %s", p.accent)
	}
}

func TestThemesFollowStylesheet(t *testing.T) {
	raw, err := os.ReadFile("../web/assets/static/cairn.css")
	if err != nil {
		t.Fatal(err)
	}
	darkCSS, lightCSS, _ := strings.Cut(string(raw), "@media print, (prefers-color-scheme: light)")
	for css, th := range map[string]theme{darkCSS: dark, lightCSS: light} {
		for i, token := range []string{"rail", "bg", "surface", "surface-2"} {
			m := regexp.MustCompile(`--` + token + `: (#[0-9a-f]{6});`).FindStringSubmatch(css)
			if m == nil || m[1] != th.behind[i].String() {
				t.Errorf("--%s is %v in cairn.css, %s here", token, m, th.behind[i])
			}
		}
		if th.surface != th.behind[2] {
			t.Error("surface")
		}
	}
}

type fakeStore struct {
	b   Brand
	err error
}

func (f *fakeStore) Brand(context.Context) (Brand, error)       { return f.b, f.err }
func (f *fakeStore) SaveBrand(_ context.Context, b Brand) error { f.b = b; return nil }

func TestLive(t *testing.T) {
	var none *Live
	if none.Name() != DefaultName {
		t.Error("nil Live is not Cairn")
	}
	none.Forget()

	base := Brand{Name: "Base", Color: "#112233", Logo: &Image{Type: SVG, Data: []byte(logo)}}
	st := &fakeStore{err: errors.New("down")}
	l := &Live{Base: base, Store: st}
	if l.Name() != "Base" {
		t.Error("a store that is down must leave the distribution")
	}
	st.err, st.b = nil, Brand{Name: "Console"}
	l.Forget()
	if got := l.Current(); got.Name != "Console" || got.Color != "#112233" || got.Logo == nil {
		t.Errorf("%+v", got)
	}
	st.err = errors.New("down")
	l.Forget()
	if l.Name() != "Console" {
		t.Error("a store that goes down must keep the last look")
	}
	st.err, st.b = nil, Brand{}
	l.Forget()
	if l.Name() != "Base" {
		t.Error("an emptied field must give its place back to the distribution")
	}

	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		l.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}
	w := get(Prefix + "logo")
	if w.Code != 200 || w.Header().Get("Content-Type") != SVG || !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("logo: %d %v", w.Code, w.Header())
	}
	if w := get(Prefix + "couleurs.css"); w.Code != 200 || !strings.Contains(w.Body.String(), "--accent:") {
		t.Errorf("css: %d %s", w.Code, w.Body)
	}
	for _, p := range []string{"logo-sombre", "", "../logo", "x"} {
		if w := get(Prefix + p); w.Code != 404 {
			t.Errorf("%q: %d", p, w.Code)
		}
	}
}

func TestDarkLogoFollowsItsLogo(t *testing.T) {
	a, b, c := &Image{Data: []byte("a")}, &Image{Data: []byte("b")}, &Image{Data: []byte("c")}
	if got := (Brand{Logo: c}).Over(Brand{Logo: a, LogoDark: b}); got.LogoDark != nil {
		t.Error("the dark logo of the distribution stayed next to another logo")
	}
	if got := (Brand{}).Over(Brand{Logo: a, LogoDark: b}); got.LogoDark != b {
		t.Error("the dark logo of the distribution is lost")
	}
}
