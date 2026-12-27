package tenant

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/brand"
)

// Shortcut leads customers to another site of the hoster: the shop, the
// invoices, a panel.
type Shortcut struct {
	Label string `bson:"label" json:"label"`
	URL   string `bson:"url" json:"url"`
}

// MaxShortcuts keeps the menu readable.
const MaxShortcuts = 10

// CleanShortcuts trims and checks them. Customers follow these links: https
// only, as for the other addresses they are given.
func CleanShortcuts(list []Shortcut) ([]Shortcut, error) {
	if len(list) > MaxShortcuts {
		return nil, errors.New("Raccourcis : dix au plus")
	}
	out := slices.Clone(list)
	for i := range out {
		l := &out[i]
		l.Label, l.URL = strings.TrimSpace(l.Label), strings.TrimSpace(l.URL)
		if l.Label == "" || utf8.RuneCountInString(l.Label) > 30 || strings.ContainsFunc(l.Label, func(r rune) bool { return !unicode.IsPrint(r) }) {
			return nil, errors.New("Raccourcis : un nom de 30 caractères au plus pour chacun")
		}
		if err := CheckURL(l.URL); err != nil {
			return nil, fmt.Errorf("Adresse du raccourci : %w", err)
		}
		if len(l.URL) > 500 {
			return nil, errors.New("Raccourcis : une adresse de 500 caractères au plus")
		}
	}
	return out, nil
}

// Defaults are what a distribution sets for the portal, where the console
// has not chosen otherwise.
type Defaults struct {
	Theme string `json:"theme,omitempty"` // brand.Themes
	// Themes are added to Cairn's own.
	Themes []brand.ThemeFile `json:"themes,omitempty"`
	Mode   string            `json:"mode,omitempty"` // brand.Modes
	Links  []Shortcut        `json:"links,omitempty"`
	// Letters replace the texts of the e-mails to customers.
	Letters []CustomLetter `json:"letters,omitempty"`
}

// Validate cleans and checks what a distribution says.
func (d *Defaults) Validate() error {
	themes, err := brand.CleanThemes(d.Themes)
	if err != nil {
		return err
	}
	d.Themes = themes
	if d.Theme != "" && brand.ThemeOf(d.Theme, d.Themes...).ID != d.Theme {
		return fmt.Errorf("theme %q inconnu", d.Theme)
	}
	if d.Mode != "" && !slices.Contains(brand.Modes, d.Mode) {
		return fmt.Errorf("mode %q inconnu : %s", d.Mode, strings.Join(brand.Modes, ", "))
	}
	if d.Letters, err = CleanLetters(d.Letters); err != nil {
		return err
	}
	links, err := CleanShortcuts(d.Links)
	d.Links = links
	return err
}

// With fills what was never chosen in the console.
func (s Settings) With(d Defaults) Settings {
	if s.Theme == "" {
		s.Theme = d.Theme
	}
	s.Themes = slices.Clone(s.Themes)
	for _, t := range d.Themes {
		if !slices.ContainsFunc(s.Themes, func(o brand.ThemeFile) bool { return o.ID == t.ID }) {
			s.Themes = append(s.Themes, t)
		}
	}
	s.Letters = slices.Clone(s.Letters)
	for _, l := range d.Letters {
		if !slices.ContainsFunc(s.Letters, l.same) {
			s.Letters = append(s.Letters, l)
		}
	}
	if s.Mode == "" {
		s.Mode = d.Mode
	}
	if s.Links == nil {
		s.Links = slices.Clone(d.Links)
	}
	return s
}

// Without is the reverse, before saving: what the distribution says already
// is not a choice, and keeps following it.
func (s Settings) Without(d Defaults) Settings {
	if s.Theme == d.Theme {
		s.Theme = ""
	}
	s.Themes = slices.DeleteFunc(slices.Clone(s.Themes), func(t brand.ThemeFile) bool { return slices.Contains(d.Themes, t) })
	s.Letters = slices.DeleteFunc(slices.Clone(s.Letters), func(l CustomLetter) bool { return slices.Contains(d.Letters, l) })
	if s.Mode == d.Mode {
		s.Mode = ""
	}
	if slices.Equal(s.Links, d.Links) {
		s.Links = nil
	}
	return s
}
