package brand

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A theme can also be brought from outside: a file, a distribution or an
// extension. It is a list of colours, never CSS, and it is refused when a text
// would be hard to read in it: Cairn writes the sheet.

const (
	// MaxThemeFile is the size of the file, MaxThemes how many are kept.
	MaxThemeFile = 16 << 10
	MaxThemes    = 20
	maxCorners   = 16
)

// Colors are the surfaces and the texts of one mode, each like #2b59c3.
type Colors struct {
	Rail         string `json:"rail" bson:"rail"`               // the menu
	RailActive   string `json:"rail-active" bson:"rail-active"` // the page being read
	Bg           string `json:"bg" bson:"bg"`
	Field        string `json:"field" bson:"field"`
	Surface      string `json:"surface" bson:"surface"` // the cards
	Surface2     string `json:"surface-2" bson:"surface-2"`
	Border       string `json:"border" bson:"border"`
	BorderStrong string `json:"border-strong" bson:"border-strong"` // around the fields
	Track        string `json:"track" bson:"track"`
	Hover        string `json:"hover" bson:"hover"`
	Text         string `json:"text" bson:"text"`
	Text2        string `json:"text-2" bson:"text-2"`
	Muted        string `json:"muted" bson:"muted"`
}

// list follows tokenNames.
func (c *Colors) list() []*string {
	return []*string{&c.Rail, &c.RailActive, &c.Bg, &c.Field, &c.Surface, &c.Surface2, &c.Border, &c.BorderStrong, &c.Track, &c.Hover, &c.Text, &c.Text2, &c.Muted}
}

// ThemeFile is a theme as it is written and kept.
type ThemeFile struct {
	ID          string `json:"id" bson:"id"`
	Label       string `json:"label" bson:"label"`
	Description string `json:"description,omitempty" bson:"description,omitempty"`
	Accent      string `json:"accent" bson:"accent"`                       // when the hoster has no colour
	Corners     int    `json:"corners,omitempty" bson:"corners,omitempty"` // of the cards, in pixels
	Light       Colors `json:"light" bson:"light"`
	Dark        Colors `json:"dark" bson:"dark"`
}

var (
	themeID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	hexRE   = regexp.MustCompile(`^#[0-9a-f]{6}$`)
)

// ParseThemeFile reads and checks one theme.
func ParseThemeFile(raw []byte) (ThemeFile, error) {
	var f ThemeFile
	if len(raw) > MaxThemeFile {
		return f, errors.New("Thème : 16 Ko au plus")
	}
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return f, fmt.Errorf("Thème illisible : %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return f, errors.New("Thème illisible : du texte suit le JSON")
	}
	return f, f.Validate()
}

// Validate cleans the theme and refuses one that could not be read.
func (f *ThemeFile) Validate() error {
	if !themeID.MatchString(f.ID) {
		return errors.New("Thème : id de 32 caractères au plus, en minuscules, chiffres ou tirets")
	}
	if ThemeOf(f.ID).ID == f.ID {
		return fmt.Errorf("Thème : l'id %s est celui d'un thème de Cairn, prends-en un autre", f.ID)
	}
	line := func(s *string, limit int) bool {
		*s = strings.TrimSpace(*s)
		return utf8.RuneCountInString(*s) <= limit && !strings.ContainsFunc(*s, func(r rune) bool { return !unicode.IsPrint(r) })
	}
	if !line(&f.Label, 30) || f.Label == "" || !line(&f.Description, 120) {
		return errors.New("Thème : un nom de 30 caractères au plus, une description de 120 au plus")
	}
	if f.Corners < 0 || f.Corners > maxCorners {
		return fmt.Errorf("Thème : corners entre 0 et %d", maxCorners)
	}
	for _, c := range slices.Concat([]*string{&f.Accent}, f.Light.list(), f.Dark.list()) {
		if *c = strings.ToLower(strings.TrimSpace(*c)); !hexRE.MatchString(*c) {
			return errors.New("Thème : accent et les treize couleurs de light et de dark sont à remplir, comme #2b59c3")
		}
	}
	t := f.Theme()
	for _, night := range []bool{false, true} {
		mode := ModeLight
		if night {
			mode = ModeDark
		}
		// The hoster's colour is adjusted to the theme, if there is a way.
		for _, color := range []string{"", "#ffff00", "#000080"} {
			if low := t.unreadable(night, color); len(low) > 0 {
				l := low[0]
				return fmt.Errorf("Thème : %s se lit mal sur %s en %s (contraste de %.1f, il faut %.1f)", l.fg, l.bg, mode, l.got, l.want)
			}
		}
	}
	return nil
}

// Theme is what the pages use.
func (f ThemeFile) Theme() Theme {
	of := func(c Colors) map[string]string {
		var list []string
		for _, s := range c.list() {
			list = append(list, *s)
		}
		return surfaces(strings.Join(list, " "), fmt.Sprintf("%dpx", f.Corners), fmt.Sprintf("%dpx", f.Corners*2/3))
	}
	return Theme{ID: f.ID, Label: f.Label, Desc: f.Description, accent: f.Accent, dark: of(f.Dark), light: of(f.Light)}
}

// File writes a theme of Cairn as one to start from: under another id. Cairn's
// own look has none, it is that of the console.
func (t Theme) File() (ThemeFile, bool) {
	f := ThemeFile{ID: "mon-" + t.ID, Label: t.Label, Description: t.Desc, Accent: t.accent}
	if t.accent == "" {
		return f, false
	}
	for to, from := range map[*Colors]map[string]string{&f.Light: t.light, &f.Dark: t.dark} {
		for i, s := range to.list() {
			*s = from[tokenNames[i]]
		}
	}
	fmt.Sscanf(t.light["radius"], "%dpx", &f.Corners)
	return f, true
}

type lowContrast struct {
	fg, bg    string
	got, want float64
}

// unreadable lists what is too faint in one mode, with the colour of the
// hoster if any.
func (t Theme) unreadable(night bool, color string) (out []lowContrast) {
	tok := t.tokens(night, color)
	check := func(want float64, fgs, bgs string) {
		for _, fg := range strings.Fields(fgs) {
			for _, bg := range strings.Fields(bgs) {
				if c := contrast(parseHex(tok[fg]), parseHex(tok[bg])); c < want {
					out = append(out, lowContrast{fg, bg, c, want})
				}
			}
		}
	}
	check(minContrast, "text text-2", "rail rail-active bg surface surface-2 field")
	check(minContrast, "muted", "rail bg surface surface-2")
	check(minContrast, "accent ok warn bad info", "bg surface")
	check(minContrast, "accent-text", "accent")
	check(minContrast, "text", "ok-soft warn-soft bad-soft info-soft")
	if t.accent != "" { // Granit's fields came before this rule
		check(3, "border-strong", "field")
	}
	return out
}

// CleanThemes checks a list of them.
func CleanThemes(list []ThemeFile) ([]ThemeFile, error) {
	if len(list) > MaxThemes {
		return nil, fmt.Errorf("Thème : %d au plus", MaxThemes)
	}
	out, seen := slices.Clone(list), map[string]bool{}
	for i := range out {
		if err := out[i].Validate(); err != nil {
			return nil, err
		}
		if seen[out[i].ID] {
			return nil, fmt.Errorf("Thème : l'id %s est en double", out[i].ID)
		}
		seen[out[i].ID] = true
	}
	return out, nil
}
