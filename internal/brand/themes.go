package brand

import (
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/kenyrb974/cairn/internal/web/assets"
)

// Themes of the customer portal. A theme changes the surfaces, the lines and
// the corners; the colour of the hoster is then worked out on those surfaces,
// so that it stays readable. Everything a theme leaves out is cairn.css's.

// Theme is one of the looks to choose from.
type Theme struct {
	ID, Label, Desc string
	accent          string // when the hoster has no colour
	dark, light     map[string]string
}

// Modes: follow the visitor's device, or always one of them.
const (
	ModeAuto  = "auto"
	ModeLight = "light"
	ModeDark  = "dark"
)

var Modes = []string{ModeAuto, ModeLight, ModeDark}

// Themes, the first one being Cairn's own.
var Themes = []Theme{
	{ID: "granit", Label: "Granit", Desc: "Compact et plat, gris pierre. Celui de la console."},
	{ID: "clarte", Label: "Clarté", Desc: "Fond clair et cartes blanches, coins arrondis.", accent: "#2f5fd0",
		dark:  surfaces("#121316 #26282e #17181c #101114 #1f2126 #2a2d34 #32353d #666c7a #3a3e47 #484d58 #f0f1f3 #c9ccd3 #a0a5b0", "10px", "7px"),
		light: surfaces("#ffffff #eaedf3 #f3f5f9 #ffffff #ffffff #e9edf4 #dde2ea #8a93a3 #dde2ea #cfd6e2 #14181f #343b47 #555e6d", "10px", "7px")},
	{ID: "foret", Label: "Forêt", Desc: "Verts profonds, coins doux.", accent: "#4f9d69",
		dark:  surfaces("#0f1a16 #22342c #14211c #0e1814 #1b2b24 #253a31 #2c4238 #4e6a5d #33493f #3f594d #ebf2ee #c3d1c9 #98ada2", "7px", "5px"),
		light: surfaces("#cfdcd3 #f7faf7 #e4ece6 #ffffff #f7faf7 #d8e4db #cfdbd2 #7a8f82 #cfdbd2 #bccdc1 #12201a #31433a #47594f", "7px", "5px")},
	{ID: "arcade", Label: "Arcade", Desc: "Violet nuit et coins nets, pour un hébergeur de jeux.", accent: "#c084fc",
		dark:  surfaces("#0f0c1b #2b2447 #151126 #0e0b19 #1e1934 #2a2346 #342c55 #6d6299 #3b325f #4a3f75 #f2effb #cfc8e6 #a79fc4", "2px", "2px"),
		light: surfaces("#d9d3ec #fcfbff #ebe7f6 #ffffff #fcfbff #e0daf0 #d8d1ea #8b80ab #d8d1ea #c8bfe0 #1a1430 #3b3357 #544b70", "2px", "2px")},
}

var tokenNames = strings.Fields("rail rail-active bg field surface surface-2 border border-strong track hover text text-2 muted")

func surfaces(colors, radius, small string) map[string]string {
	out := map[string]string{"radius": radius, "radius-sm": small}
	for i, c := range strings.Fields(colors) {
		out[tokenNames[i]] = c
	}
	return out
}

// ThemeOf finds a theme, also among those brought from outside; Cairn's own
// when there is none of that name.
func ThemeOf(id string, added ...ThemeFile) Theme {
	if i := slices.IndexFunc(added, func(f ThemeFile) bool { return f.ID == id }); i >= 0 {
		return added[i].Theme()
	}
	if i := slices.IndexFunc(Themes, func(t Theme) bool { return t.ID == id }); i >= 0 {
		return Themes[i]
	}
	return Themes[0]
}

var tokenRE = regexp.MustCompile(`--([a-z0-9-]+):\s*([^;]+);`)

// base reads the tokens of cairn.css: a forced mode has to state them all,
// since cairn.css follows the device.
var base = sync.OnceValue(func() (out struct{ dark, light map[string]string }) {
	raw, err := fs.ReadFile(assets.Files(), "cairn.css")
	if err != nil {
		panic(err) // embedded
	}
	read := func(css string) map[string]string {
		_, css, _ = strings.Cut(css, ":root {")
		css, _, _ = strings.Cut(css, "}")
		m := map[string]string{}
		for _, t := range tokenRE.FindAllStringSubmatch(css, -1) {
			m[t[1]] = t[2]
		}
		return m
	}
	before, after, _ := strings.Cut(string(raw), "@media print, (prefers-color-scheme: light)")
	out.dark = read(before)
	out.light = maps.Clone(out.dark)
	maps.Copy(out.light, read(after))
	return out
})

// tokens are all those of one mode, with the colour of the hoster if any.
func (t Theme) tokens(night bool, color string) map[string]string {
	from, own, toward, soft := base().light, t.light, black, light.soft
	if night {
		from, own, toward, soft = base().dark, t.dark, white, dark.soft
	}
	out := maps.Clone(from)
	maps.Copy(out, own)
	if color == "" {
		color = t.accent
	}
	if color != "" {
		on := theme{surface: parseHex(out["surface"]), toward: toward, soft: soft}
		for _, k := range []string{"rail", "bg", "surface", "surface-2"} {
			on.behind = append(on.behind, parseHex(out[k]))
		}
		p := on.palette(parseHex(color))
		out["accent"], out["accent-hover"], out["accent-soft"], out["accent-text"] = p.accent.String(), p.hover.String(), p.soft.String(), p.text.String()
	}
	return out
}

func rule(scheme string, tokens map[string]string) string {
	var b strings.Builder
	b.WriteString(":root{color-scheme:" + scheme)
	for _, k := range slices.Sorted(maps.Keys(tokens)) {
		b.WriteString(";--" + k + ":" + tokens[k])
	}
	b.WriteString("}")
	return b.String()
}

// CSS comes after cairn.css. color is the hoster's, "" for the theme's own.
func (t Theme) CSS(mode, color string) string {
	d, l := rule("dark", t.tokens(true, color)), rule("light", t.tokens(false, color))
	switch mode {
	case ModeLight:
		return l + "\n"
	case ModeDark:
		return d + "\n@media print{" + l + "}\n"
	}
	return d + "\n@media print,(prefers-color-scheme:light){" + l + "}\n"
}

// Swatch is a small drawing of a theme, half light and half dark: the
// colours to give to its parts.
type Swatch struct{ Rail, Bg, Surface, Text, Accent string }

func (t Theme) Swatches(color string) (day, night Swatch) {
	of := func(m map[string]string) Swatch {
		return Swatch{m["rail"], m["bg"], m["surface"], m["muted"], m["accent"]}
	}
	return of(t.tokens(false, color)), of(t.tokens(true, color))
}
