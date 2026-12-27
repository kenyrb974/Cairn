package brand

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func square(t *testing.T, side int, ink func(x, y int) color.NRGBA) *Image {
	t.Helper()
	m := image.NewNRGBA(image.Rect(0, 0, side, side))
	for y := range side {
		for x := range side {
			m.SetNRGBA(x, y, ink(x, y))
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		t.Fatal(err)
	}
	return &Image{Type: PNG, Data: b.Bytes()}
}

func drawnBy(t *testing.T, data []byte, err error) image.Image {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	m, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func at(m image.Image, x, y int) color.NRGBA {
	return color.NRGBAModel.Convert(m.At(x, y)).(color.NRGBA)
}

func TestAppIcon(t *testing.T) {
	red, blue, clear := color.NRGBA{255, 0, 0, 255}, color.NRGBA{0, 0, 255, 255}, color.NRGBA{}
	night := color.NRGBA{0x11, 0x1a, 0x30, 255}
	dot := square(t, 40, func(x, y int) color.NRGBA {
		if x > 0 && y > 0 && x < 39 && y < 39 {
			return red
		}
		return clear
	})
	plain := square(t, 700, func(x, y int) color.NRGBA { return blue })
	svg := &Image{Type: SVG, Data: []byte("<svg/>")}

	for _, size := range AppIconSizes {
		l := &Live{Base: Brand{Icon: dot}}
		data, err := l.AppIcon(size, "#111a30", "#ffffff")
		m := drawnBy(t, data, err)
		if m.Bounds().Dx() != size || m.Bounds().Dy() != size || at(m, 0, 0) != night || at(m, size/2, size/2) != red {
			t.Errorf("%d: %v, corner %v, middle %v", size, m.Bounds(), at(m, 0, 0), at(m, size/2, size/2))
		}
		data, err = (&Live{Base: Brand{Icon: plain}}).AppIcon(size, "#111a30", "#ffffff")
		if m := drawnBy(t, data, err); at(m, 0, 0) != blue || at(m, size-1, size-1) != blue {
			t.Errorf("%d: an icon with its own background must fill the square", size)
		}
	}
	// A PNG logo serves when the icon is an SVG; with SVG only, Cairn's mark.
	data, err := (&Live{Base: Brand{Icon: svg, Logo: plain}}).AppIcon(180, "#111a30", "#ffffff")
	if at(drawnBy(t, data, err), 90, 90) != blue {
		t.Error("the PNG logo is not used")
	}
	for _, l := range []*Live{nil, {Base: Brand{Logo: svg}}} {
		data, err := l.AppIcon(180, "#111a30", "#00ff00")
		if at(drawnBy(t, data, err), 90, 90) != (color.NRGBA{0, 255, 0, 255}) {
			t.Error("Cairn's mark is not drawn")
		}
	}
	if (Brand{Logo: svg}).AppIconReady() || !(Brand{Logo: plain}).AppIconReady() || !(Brand{}).AppIconReady() {
		t.Error("AppIconReady")
	}

	data, err = (&Live{Base: Brand{Icon: dot}}).AppBadge()
	if m := drawnBy(t, data, err); at(m, 0, 0).A != 0 || at(m, 48, 48) != (color.NRGBA{255, 255, 255, 255}) {
		t.Error("badge")
	}
	l := &Live{Base: Brand{Icon: dot}}
	if l.AppIconMark("#111a30", "") == l.AppIconMark("#ffffff", "") || l.AppIconMark("#111a30", "") == (&Live{Base: Brand{Icon: plain}}).AppIconMark("#111a30", "") {
		t.Error("the mark does not follow the drawing")
	}
}
