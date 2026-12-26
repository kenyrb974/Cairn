package brand

import (
	"encoding/json"
	"strings"
	"testing"
)

// A theme of Cairn taken as a start is a theme that can be added.
func TestThemeFileFromCairn(t *testing.T) {
	for _, th := range Themes {
		f, ok := th.File()
		if ok != (th.accent != "") {
			t.Errorf("%s: %v", th.ID, ok)
		}
		if !ok {
			continue
		}
		raw, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		back, err := ParseThemeFile(append([]byte("\xef\xbb\xbf"), raw...)) // as Windows writes it
		if err != nil || back != f {
			t.Errorf("%s: %v\n%+v\n%+v", th.ID, err, back, f)
		}
		got := ThemeOf(f.ID, f)
		if got.ID != "mon-"+th.ID || got.light["surface"] != th.light["surface"] || got.dark["muted"] != th.dark["muted"] || got.light["radius"] != th.light["radius"] {
			t.Errorf("%s: %+v", th.ID, got)
		}
	}
}

func TestThemeFileRefused(t *testing.T) {
	good, _ := ThemeOf("arcade").File()
	for name, c := range map[string]struct {
		change func(*ThemeFile)
		want   string
	}{
		"id of Cairn":       {func(f *ThemeFile) { f.ID = "granit" }, "celui d'un thème de Cairn"},
		"id":                {func(f *ThemeFile) { f.ID = "../x" }, "id de 32"},
		"no name":           {func(f *ThemeFile) { f.Label = " " }, "un nom"},
		"two lines":         {func(f *ThemeFile) { f.Description = "a\nb" }, "une description"},
		"corners":           {func(f *ThemeFile) { f.Corners = 40 }, "corners"},
		"missing colour":    {func(f *ThemeFile) { f.Dark.Hover = "" }, "treize couleurs"},
		"css":               {func(f *ThemeFile) { f.Light.Bg = "#fff;}body{display:none" }, "treize couleurs"},
		"url":               {func(f *ThemeFile) { f.Accent = "url(https://x.example)" }, "treize couleurs"},
		"faint text":        {func(f *ThemeFile) { f.Light.Muted = "#c0c0c0" }, "muted se lit mal sur rail en light"},
		"faint in the dark": {func(f *ThemeFile) { f.Dark.Text = "#444444" }, "text se lit mal sur rail en dark"},
		"lost fields":       {func(f *ThemeFile) { f.Light.BorderStrong = f.Light.Field }, "border-strong se lit mal sur field"},
		"no accent works":   {func(f *ThemeFile) { f.Light.Surface = "#777777" }, "se lit mal"},
	} {
		f := good
		c.change(&f)
		if err := f.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	raw, _ := json.Marshal(good)
	for name, text := range map[string]string{
		"not JSON":      "x",
		"unknown field": strings.Replace(string(raw), `"id"`, `"css":"","id"`, 1),
		"more text":     string(raw) + "{}",
		"too big":       string(raw) + strings.Repeat(" ", MaxThemeFile),
	} {
		if _, err := ParseThemeFile([]byte(text)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := CleanThemes([]ThemeFile{good, good}); err == nil {
		t.Error("twice the same id")
	}
}
