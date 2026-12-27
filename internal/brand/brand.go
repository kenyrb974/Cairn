// Package brand holds how a hoster dresses Cairn: a name, a colour, a logo
// and an icon. It is shared by the console, the status page and the customer
// portal, so it imports none of them.
//
// Each part comes from the console when it is set there, otherwise from the
// distribution (package distribution), otherwise from Cairn itself.
package brand

import (
	"bytes"
	"encoding/xml"
	"errors"
	"image/png"
	"io"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// DefaultName is what an undressed Cairn is called.
const DefaultName = "Cairn"

const (
	// MaxImage bounds each image: they are served on every page.
	MaxImage  = 256 << 10
	maxName   = 40
	maxPixels = 2048 // width or height of a PNG
)

// UserError is a sentence written for the person who fills the form.
type UserError string

func (e UserError) Error() string { return string(e) }

var (
	ErrName  = UserError("Nom invalide : 40 caractères au plus, sur une ligne, sans « : ».")
	ErrColor = UserError("Couleur invalide : écris-la comme #2b59c3.")
	ErrImage = UserError("Image refusée : il faut un fichier SVG ou PNG de 256 Ko au plus, et de 2048 pixels de côté au plus.")
)

// Image is a logo or an icon.
type Image struct {
	Type string `bson:"type"` // SVG or PNG
	Data []byte `bson:"data"`
}

// Content types of the images.
const (
	SVG = "image/svg+xml"
	PNG = "image/png"
)

// Brand is what was chosen; an empty field was not.
type Brand struct {
	Name     string `bson:"name,omitempty"`
	Color    string `bson:"color,omitempty"` // "#rrggbb"
	Logo     *Image `bson:"logo,omitempty"`
	LogoDark *Image `bson:"logo_dark,omitempty"` // on a dark background; Logo when nil
	Icon     *Image `bson:"icon,omitempty"`      // browser tab; Logo when nil

	// Fonts only come from the distribution: the console never stores them.
	Fonts Fonts `bson:"-"`
}

var colorRE = regexp.MustCompile(`^#[0-9a-f]{6}$`)

// Validate tidies the brand and refuses what cannot be shown.
func (b *Brand) Validate() error {
	b.Name, b.Color = strings.TrimSpace(b.Name), strings.ToLower(strings.TrimSpace(b.Color))
	// A colon separates the name from the account in authentication apps.
	if !utf8.ValidString(b.Name) || utf8.RuneCountInString(b.Name) > maxName || strings.Contains(b.Name, ":") ||
		strings.ContainsFunc(b.Name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return ErrName
	}
	if b.Color != "" && !colorRE.MatchString(b.Color) {
		return ErrColor
	}
	for _, i := range []*Image{b.Logo, b.LogoDark, b.Icon} {
		if i == nil {
			continue
		}
		if checked, err := NewImage(i.Data); err != nil || checked.Type != i.Type {
			return ErrImage
		}
	}
	return nil
}

// Over completes b with what base sets.
func (b Brand) Over(base Brand) Brand {
	if b.Name == "" {
		b.Name = base.Name
	}
	if b.Color == "" {
		b.Color = base.Color
	}
	if b.Logo == nil {
		b.Logo = base.Logo
		// A dark logo goes with its light one.
		if b.LogoDark == nil {
			b.LogoDark = base.LogoDark
		}
	}
	if b.Icon == nil {
		b.Icon = base.Icon
	}
	b.Fonts = base.Fonts
	return b
}

// NewImage recognises an image from its content, never from its name.
func NewImage(data []byte) (*Image, error) {
	if len(data) == 0 || len(data) > MaxImage {
		return nil, ErrImage
	}
	if c, err := png.DecodeConfig(bytes.NewReader(data)); err == nil {
		if c.Width > maxPixels || c.Height > maxPixels {
			return nil, ErrImage
		}
		return &Image{Type: PNG, Data: data}, nil
	}
	if err := checkSVG(data); err != nil {
		return nil, ErrImage
	}
	return &Image{Type: SVG, Data: data}, nil
}

// checkSVG wants one well-formed <svg>, without a DTD nor a script. An <img>
// never runs a script, and the handler forbids it again for who opens the
// file itself: this only refuses early what has no place in a logo.
func checkSVG(data []byte) error {
	d := xml.NewDecoder(bytes.NewReader(data))
	root := false
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			if !root {
				return errors.New("no svg")
			}
			return nil
		}
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.Directive:
			if strings.Contains(string(t), "[") {
				return errors.New("dtd")
			}
		case xml.StartElement:
			if !root && t.Name.Local != "svg" {
				return errors.New("not an svg")
			}
			root = true
			if n := strings.ToLower(t.Name.Local); n == "script" || n == "foreignobject" {
				return errors.New("script")
			}
			for _, a := range t.Attr {
				if strings.HasPrefix(strings.ToLower(a.Name.Local), "on") {
					return errors.New("script")
				}
			}
		}
	}
}
