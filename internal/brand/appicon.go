package brand

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"strconv"
)

// The icon of the portal once installed on a phone. Phones cut it into their
// own shape and iPhones only read PNG, on a full background: it is drawn from
// the PNG of the hoster, whatever its size.

// AppIconSizes: 180 for iPhones, 192 and 512 for Android.
var AppIconSizes = []int{180, 192, 512}

const (
	// inset leaves the drawing whole once cut into a circle.
	inset       = .62
	maxRendered = 12
	badgeSize   = 96
)

// png gives the image to draw from, nil when there is only an SVG or nothing.
func (b Brand) png() *Image {
	for _, i := range []*Image{b.Icon, b.Logo} {
		if i != nil && i.Type == PNG {
			return i
		}
	}
	return nil
}

// AppIconReady is false when the hoster has a logo that a phone cannot show.
func (b Brand) AppIconReady() bool { return b.png() != nil || b.Icon == nil && b.Logo == nil }

// AppIcon draws the icon on a background such as "#111a30", in PNG.
func (l *Live) AppIcon(size int, background, accent string) ([]byte, error) {
	return l.rendered("icon", size, background, accent, func(src *image.NRGBA) image.Image {
		bg, at, share := parseHex(background), mark(parseHex(accent)), inset
		if src != nil {
			at = pixels(src, full(src))
			if full(src) {
				share = 1
			}
		}
		return render(size, share, at, func(c [4]float64) color.NRGBA {
			mixed := rgb{c[0], c[1], c[2]}
			for i := range mixed {
				mixed[i] += bg[i] * (1 - c[3])
			}
			return color.NRGBA{byte8(mixed[0]), byte8(mixed[1]), byte8(mixed[2]), 255}
		})
	})
}

// AppBadge is the outline Android shows in its status bar: white, on nothing.
func (l *Live) AppBadge() ([]byte, error) {
	return l.rendered("badge", badgeSize, "", "", func(src *image.NRGBA) image.Image {
		at := mark(white)
		if src != nil && !full(src) { // a full image would be a plain square
			at = pixels(src, false)
		}
		return render(badgeSize, .9, at, func(c [4]float64) color.NRGBA { return color.NRGBA{255, 255, 255, byte8(c[3] * 255)} })
	})
}

// AppIconMark changes with what the icon is drawn from.
func (l *Live) AppIconMark(background, accent string) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s|%s|", background, accent)
	if i := l.Current().png(); i != nil {
		h.Write(i.Data)
	}
	return hex.EncodeToString(h.Sum(nil)[:6])
}

func (l *Live) rendered(what string, size int, background, accent string, drawn func(*image.NRGBA) image.Image) ([]byte, error) {
	key := what + strconv.Itoa(size) + l.AppIconMark(background, accent)
	if l != nil {
		l.drawing.Lock()
		defer l.drawing.Unlock()
		if out, ok := l.drawn[key]; ok {
			return out, nil
		}
	}
	var src *image.NRGBA
	if i := l.Current().png(); i != nil {
		img, err := png.Decode(bytes.NewReader(i.Data))
		if err != nil {
			return nil, err
		}
		src = image.NewNRGBA(image.Rect(0, 0, img.Bounds().Dx(), img.Bounds().Dy()))
		draw.Draw(src, src.Bounds(), img, img.Bounds().Min, draw.Src)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, drawn(src)); err != nil {
		return nil, err
	}
	if l != nil {
		if l.drawn == nil || len(l.drawn) >= maxRendered {
			l.drawn = map[string][]byte{}
		}
		l.drawn[key] = buf.Bytes()
	}
	return buf.Bytes(), nil
}

// full reports whether an image has its own background.
func full(m *image.NRGBA) bool {
	b := m.Bounds()
	for _, p := range []image.Point{{0, 0}, {b.Dx() - 1, 0}, {0, b.Dy() - 1}, {b.Dx() - 1, b.Dy() - 1}} {
		if m.NRGBAAt(p.X, p.Y).A < 250 {
			return false
		}
	}
	return b.Dx() == b.Dy()
}

// A drawing gives the colour at a place between 0 and 1: red, green, blue up
// to 255, already multiplied by the opacity, which comes last, up to 1.
type drawing struct {
	at     func(x, y float64) [4]float64
	detail int // pixels across
}

// pixels centres an image in the square, between its pixels in a straight
// line. edge carries on its border, for one that fills the square.
func pixels(m *image.NRGBA, edge bool) drawing {
	w, h := m.Bounds().Dx(), m.Bounds().Dy()
	side := float64(max(w, h))
	get := func(x, y int) (c [4]float64) {
		if edge {
			x, y = min(max(x, 0), w-1), min(max(y, 0), h-1)
		}
		if x < 0 || y < 0 || x >= w || y >= h {
			return c
		}
		p := m.NRGBAAt(x, y)
		a := float64(p.A) / 255
		return [4]float64{float64(p.R) * a, float64(p.G) * a, float64(p.B) * a, a}
	}
	return drawing{detail: max(w, h), at: func(x, y float64) (c [4]float64) {
		px, py := x*side-(side-float64(w))/2-.5, y*side-(side-float64(h))/2-.5
		x0, y0 := math.Floor(px), math.Floor(py)
		fx, fy := px-x0, py-y0
		for _, n := range [4][3]float64{{0, 0, (1 - fx) * (1 - fy)}, {1, 0, fx * (1 - fy)}, {0, 1, (1 - fx) * fy}, {1, 1, fx * fy}} {
			p := get(int(x0+n[0]), int(y0+n[1]))
			for i := range c {
				c[i] += p[i] * n[2]
			}
		}
		return c
	}}
}

// mark is that of Cairn, as in cairnMark.
func mark(c rgb) drawing {
	return drawing{detail: 128, at: func(x, y float64) [4]float64 {
		x, y = x*26+3, y*26+4.25 // the part of its 32 by 32 square that is drawn
		for _, e := range [][3]float64{{25, 11, 4.5}, {16.5, 8, 3.8}, {9, 5, 3}} {
			if dx, dy := (x-16)/e[1], (y-e[0])/e[2]; dx*dx+dy*dy <= 1 {
				return [4]float64{c[0], c[1], c[2], 1}
			}
		}
		return [4]float64{}
	}}
}

// render draws d in the middle of a square, over share of its side.
func render(size int, share float64, d drawing, ink func([4]float64) color.NRGBA) image.Image {
	out := image.NewNRGBA(image.Rect(0, 0, size, size))
	n := min(max(3, int(math.Ceil(float64(d.detail)/(float64(size)*share)))), 12) // samples across a pixel
	for py := range size {
		for px := range size {
			var c [4]float64
			for s := range n * n {
				x := (float64(px) + (float64(s%n)+.5)/float64(n)) / float64(size)
				y := (float64(py) + (float64(s/n)+.5)/float64(n)) / float64(size)
				x, y = (x-.5)/share+.5, (y-.5)/share+.5
				if x < 0 || y < 0 || x > 1 || y > 1 {
					continue
				}
				for i, v := range d.at(x, y) {
					c[i] += v / float64(n*n)
				}
			}
			out.SetNRGBA(px, py, ink(c))
		}
	}
	return out
}

func byte8(v float64) uint8 { return uint8(math.Round(min(max(v, 0), 255))) }

// AppColors are the background of the icon and of the application, and the
// accent, for a mode of the portal.
func (t Theme) AppColors(mode, hoster string) (background, accent string) {
	day, night := t.Swatches(hoster)
	s := day
	if mode == ModeDark {
		s = night
	}
	return cmp.Or(s.Bg, "#ffffff"), s.Accent
}
