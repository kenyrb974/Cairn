package sdk

import (
	"io"
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

func TestTexts(t *testing.T) {
	files := fstest.MapFS{
		"lang/en.json": {Data: []byte(`{"Serveurs": "Servers", "%d sur %s": "on %[2]s: %[1]d", "%d mis": "%s put", "100 % sûr": "100% sure", "Vide": ""}`)},
	}
	texts, err := ReadTexts(files, "lang")
	if err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	en, fr := texts.In("en"), texts.In("fr")
	for _, c := range [][2]string{
		{en("Serveurs"), "Servers"},
		{fr("Serveurs"), "Serveurs"},
		{en("%d sur %s", 3, "node1"), "on node1: 3"},
		{fr("%d sur %s", 3, "node1"), "3 sur node1"},
		{en("100 % sûr"), "100% sure"},
		{en("%d mis", 4), "4 mis"}, // a wrong translation never shows
		{en("%d sur %s", 3, "50%!"), "on 50%!: 3"},
		{en("Absent"), "Absent"}, {en("Absent"), "Absent"},
		{en("Vide"), "Vide"},
	} {
		if c[0] != c[1] {
			t.Errorf("got %q, want %q", c[0], c[1])
		}
	}
	os.Stderr = old
	w.Close()
	said, _ := io.ReadAll(r)
	if got := string(said); strings.Count(got, "\n") != 3 || strings.Count(got, `no translation: "Absent"`) != 1 || !strings.Contains(got, `same values: "%d mis"`) {
		t.Errorf("journal: %s", got)
	}

	for name, files := range map[string]fstest.MapFS{
		"nothing": {},
		"broken":  {"lang/en.json": {Data: []byte(`{"a":`)}},
		"nested":  {"lang/en.json": {Data: []byte(`{"a":{"b":"c"}}`)}},
	} {
		if _, err := ReadTexts(files, "lang"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
