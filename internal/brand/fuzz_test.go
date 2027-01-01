package brand

import (
	"encoding/json"
	"testing"
)

// A theme that is accepted can be exported and read again.
func FuzzParseThemeFile(f *testing.F) {
	for _, t := range Themes {
		if file, ok := t.File(); ok {
			file.ID = "essai"
			raw, _ := json.Marshal(file)
			f.Add(raw)
		}
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		a, err := ParseThemeFile(raw)
		if err != nil {
			return
		}
		out, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		if b, err := ParseThemeFile(out); err != nil || b != a {
			t.Errorf("%s read again as %+v (%v)", out, b, err)
		}
	})
}

func FuzzNewImage(f *testing.F) {
	for _, s := range []string{`<svg xmlns="http://www.w3.org/2000/svg"/>`, `<!DOCTYPE svg [<!ENTITY a "b">]><svg/>`, `<svg onload="x"/>`, "\x89PNG\r\n\x1a\n"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(_ *testing.T, raw []byte) { _, _ = NewImage(raw) })
}
