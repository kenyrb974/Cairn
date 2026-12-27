package extension

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

func testEntry() Entry {
	return Entry{ID: "org.example.tool", Name: "Outil", Repository: "someone/tool", Key: testKey}
}

func TestParseCatalogue(t *testing.T) {
	file := func(edit func(*Catalogue)) []byte {
		c := Catalogue{Schema: 1, Name: "Test", Extensions: []Entry{testEntry()}}
		edit(&c)
		raw, _ := json.Marshal(c)
		return raw
	}
	if c, err := ParseCatalogue(file(func(*Catalogue) {})); err != nil || c.Extensions[0].Fingerprint() == "" {
		t.Fatalf("%v %+v", err, c)
	}
	if _, err := ParseCatalogue([]byte(`{"schema":1,"name":"x","later":true,"extensions":[]}`)); err != nil {
		t.Errorf("a field of a later version: %v", err)
	}
	for name, edit := range map[string]func(*Catalogue){
		"schema":     func(c *Catalogue) { c.Schema = 2 },
		"no name":    func(c *Catalogue) { c.Name = " " },
		"id":         func(c *Catalogue) { c.Extensions[0].ID = "../x" },
		"twice":      func(c *Catalogue) { c.Extensions = append(c.Extensions, testEntry()) },
		"control":    func(c *Catalogue) { c.Extensions[0].Name = "a\u202eb" },
		"long":       func(c *Catalogue) { c.Extensions[0].Description = strings.Repeat("a", 301) },
		"no key":     func(c *Catalogue) { c.Extensions[0].Key = "" },
		"short key":  func(c *Catalogue) { c.Extensions[0].Key = "AAAA" },
		"repo":       func(c *Catalogue) { c.Extensions[0].Repository = "https://github.com/someone/tool" },
		"repo + tag": func(c *Catalogue) { c.Extensions[0].Repository = "someone/tool@v1" },
		"prefix":     func(c *Catalogue) { c.Extensions[0].TagPrefix = "tool-" },
		"prefix up":  func(c *Catalogue) { c.Extensions[0].TagPrefix = "/tool/" },
		"too many":   func(c *Catalogue) { c.Extensions = make([]Entry, 501) },
	} {
		if _, err := ParseCatalogue(file(edit)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for _, raw := range []string{"", "<html>", "[]", "null"} {
		if _, err := ParseCatalogue([]byte(raw)); err == nil {
			t.Errorf("%q accepted", raw)
		}
	}
}

func TestReadCatalogue(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Write([]byte(`{"schema":1,"name":"Test","extensions":[]}`))
		case "/moved":
			http.Redirect(w, r, "/ok", http.StatusFound)
		case "/plain":
			http.Redirect(w, r, "http://example.com/", http.StatusFound)
		case "/big":
			w.Write(make([]byte, maxCatalogue+1))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	for path, want := range map[string]string{"/ok": "", "/moved": "", "/plain": "redirection", "/big": "trop gros", "/none": "404"} {
		c, err := ReadCatalogue(t.Context(), srv.Client(), nil, srv.URL+path)
		if want == "" && (err != nil || c.Name != "Test") || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v", path, err)
		}
	}
	// The real client never reaches this machine.
	if _, err := ReadCatalogue(t.Context(), nil, nil, srv.URL+"/ok"); err == nil || !strings.Contains(err.Error(), "adresse publique") {
		t.Errorf("a private address: %v", err)
	}
	for _, bad := range []string{"http://example.com/a", "https://a:b@example.com/", "file:///etc/passwd", "https://", "",
		"github:owner/repo", "github:owner/repo/list.txt", "github:owner/repo/../x.json", "github:owner/repo/a b.json", "github:owner/repo/x.json?ref=a"} {
		if CheckCatalogueURL(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}
