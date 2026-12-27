package brand

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Fonts are brought by a distribution, never set in the console: a font is a
// licence to respect, which the hoster checks when building the distribution.
// A family left empty stays Cairn's.
type Fonts struct {
	Title []Font // titles, name of the hoster, large figures
	Text  []Font // everything else
	Mono  []Font // addresses, commands, logs
}

// Font is one WOFF2 file, for one weight or a range of them.
type Font struct {
	Weight string // "400", or "300 900" for a variable font
	Data   []byte
}

const (
	// MaxFont bounds each file: they are loaded with the first page.
	MaxFont = 256 << 10
	// MaxFonts bounds the files of one family.
	MaxFonts = 4
)

var weightRE = regexp.MustCompile(`^([1-9]00)(?: ([1-9]00))?$`)

// NewFont recognises a WOFF2 file from its content. Without a weight it is
// the regular one.
func NewFont(data []byte, weight string) (Font, error) {
	if weight == "" {
		weight = "400"
	}
	m := weightRE.FindStringSubmatch(weight)
	if m == nil || m[2] != "" && m[2] <= m[1] {
		return Font{}, UserError("graisse " + strconv.Quote(weight) + ` : écris "400", ou "300 900" pour une police variable`)
	}
	if len(data) > MaxFont || !bytes.HasPrefix(data, []byte("wOF2")) {
		return Font{}, UserError(fmt.Sprintf("police refusée : il faut un fichier WOFF2 de %d Ko au plus", MaxFont>>10))
	}
	return Font{Weight: weight, Data: data}, nil
}

// family is a place of cairn.css that takes a font.
type family struct {
	name, css string // of the files served, and in the style sheet
	fonts     []Font
	tokens    string // %s is the family
}

// What Cairn shows when a character is missing from the font.
const (
	textFallback = `"Hanken Grotesk",system-ui,sans-serif`
	monoFallback = `"Martian Mono",ui-monospace,monospace`
)

func (f Fonts) families() []family {
	return []family{
		{"texte", "Brand Text", f.Text, "--font:%s," + textFallback + ";--font-num:var(--font);--num-spacing:0;"},
		{"titres", "Brand Title", f.Title, "--font-title:%s," + textFallback + ";--title-spacing:-.015em;--font-figure:var(--font-title);--figure-spacing:-.02em;"},
		{"mono", "Brand Mono", f.Mono, "--mono:%s," + monoFallback + ";--font-address:var(--mono);"},
	}
}

func (f Fonts) empty() bool { return len(f.Title)+len(f.Text)+len(f.Mono) == 0 }

// stylesheet declares the fonts and gives them their places. address is where
// a file is served.
func (f Fonts) stylesheet(address func(name string) string) string {
	var faces, tokens strings.Builder
	for _, x := range f.families() {
		if len(x.fonts) == 0 {
			continue
		}
		for i, font := range x.fonts {
			fmt.Fprintf(&faces, "@font-face{font-family:%q;font-weight:%s;font-display:swap;src:url(%q) format(\"woff2\")}\n", x.css, font.Weight, address(fontFile(x.name, i)))
		}
		fmt.Fprintf(&tokens, x.tokens, strconv.Quote(x.css))
	}
	return faces.String() + ":root{" + tokens.String() + "}\n"
}

func fontFile(family string, i int) string { return fmt.Sprintf("%s-%d.woff2", family, i+1) }
