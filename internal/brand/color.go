package brand

import (
	"fmt"
	"math"
)

// One colour is chosen; Cairn draws from it what each theme needs, dark
// enough or light enough to stay readable. States (ok, warning, problem) keep
// their own colours: they carry a meaning.

type rgb [3]float64 // 0 to 255

// theme lists the tokens of cairn.css the accent is written on.
// TestThemesFollowStylesheet compares them.
type theme struct {
	surface rgb
	behind  []rgb
	toward  rgb // where to go for more contrast
	soft    float64
}

var (
	black = rgb{0, 0, 0}
	white = rgb{255, 255, 255}

	dark = theme{surface: parseHex("#252c31"), toward: white, soft: .16,
		behind: []rgb{parseHex("#161b1e"), parseHex("#1d2327"), parseHex("#252c31"), parseHex("#2e363c")}}
	light = theme{surface: parseHex("#fafbfb"), toward: black, soft: .12,
		behind: []rgb{parseHex("#d2d9dc"), parseHex("#e7ebec"), parseHex("#fafbfb"), parseHex("#dce2e5")}}
)

// minContrast is that of WCAG AA for text.
const minContrast = 4.5

func parseHex(s string) rgb {
	var r, g, b int
	fmt.Sscanf(s, "#%02x%02x%02x", &r, &g, &b)
	return rgb{float64(r), float64(g), float64(b)}
}

func (c rgb) String() string {
	return fmt.Sprintf("#%02x%02x%02x", int(math.Round(c[0])), int(math.Round(c[1])), int(math.Round(c[2])))
}

// mix takes share of c and the rest of o.
func (c rgb) mix(o rgb, share float64) rgb {
	for i := range c {
		c[i] = math.Round(c[i]*share + o[i]*(1-share))
	}
	return c
}

func (c rgb) luminance() float64 {
	lin := func(v float64) float64 {
		v /= 255
		if v <= .04045 {
			return v / 12.92
		}
		return math.Pow((v+.055)/1.055, 2.4)
	}
	return .2126*lin(c[0]) + .7152*lin(c[1]) + .0722*lin(c[2])
}

func contrast(a, b rgb) float64 {
	x, y := a.luminance(), b.luminance()
	if x < y {
		x, y = y, x
	}
	return (x + .05) / (y + .05)
}

type palette struct{ accent, hover, soft, text rgb }

func (t theme) palette(c rgb) palette {
	readable := func(a rgb) bool {
		for _, b := range t.behind {
			if contrast(a, b) < minContrast {
				return false
			}
		}
		return true
	}
	p := palette{accent: c}
	for share := 1.0; !readable(p.accent) && share > 0; share -= .02 {
		p.accent = c.mix(t.toward, share)
	}
	p.hover = p.accent.mix(t.toward, .75)
	p.soft = p.accent.mix(t.surface, t.soft)
	p.text = white
	if contrast(black, p.accent) > contrast(white, p.accent) {
		p.text = parseHex("#12191d")
		if contrast(p.text, p.accent) < minContrast {
			p.text = black
		}
	}
	return p
}

func (p palette) css() string {
	return fmt.Sprintf("--accent:%s;--accent-hover:%s;--accent-soft:%s;--accent-text:%s", p.accent, p.hover, p.soft, p.text)
}

// stylesheet comes after cairn.css and only changes its accent.
func stylesheet(color string) string {
	c := parseHex(color)
	return ":root{" + dark.palette(c).css() + "}\n@media print,(prefers-color-scheme:light){:root{" + light.palette(c).css() + "}}\n"
}
