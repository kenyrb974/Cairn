package extension

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"go/format"
	"strings"
	"text/template"
)

//go:embed project
var projectFiles embed.FS

// Project is what `cairn extensions new` asks.
type Project struct {
	ID, Name, Description, Author, License string
	Python                                 bool // Go otherwise
	Portal                                 bool // with a page for the customers
}

// Files gives, by path, a first extension that works. cairn is the version that runs.
func (p Project) Files(cairn string) (map[string][]byte, error) {
	if err := CheckID(p.ID); err != nil {
		return nil, err
	}
	slug := p.ID[strings.LastIndex(p.ID, ".")+1:]
	if p.Name == "" {
		p.Name = slug
	}
	if p.Description == "" {
		p.Description = "À décrire : ce que fait " + p.Name + "."
	}
	data := struct {
		Project
		Slug, Menu, SDK, Dist, Folder string
	}{Project: p, Slug: slug, Menu: cut(p.Name, 29), SDK: "main", Dist: "dist"}
	if v, err := ParseSemver(strings.TrimPrefix(cairn, "v")); err == nil {
		data.SDK = "v" + v.String()
	}
	manifest := ManifestFile
	files := map[string]string{"LISEZMOI.md": "LISEZMOI.md.tmpl"}
	out := map[string][]byte{".gitignore": []byte("/dist/\n*.tar.gz\n*.sig\n# la clé qui signe, comme dans LISEZMOI.md\n/ma-cle\n")}
	if p.Python { // in a folder of its own: pack takes everything there
		data.Dist, data.Folder = "extension", "extension/"
		manifest = "extension/" + ManifestFile
		files["extension/main.py"] = "main.py.tmpl"
		raw, err := projectFiles.ReadFile("project/cairn.py")
		if err != nil {
			return nil, err
		}
		out["extension/cairn.py"] = raw
	} else {
		files["main.go"] = "main.go.tmpl"
		out["go.mod"] = fmt.Appendf(nil, "module %s\n\ngo 1.26\n", slug)
	}
	files[manifest] = "cairn-extension.json"
	words, err := projectFiles.ReadFile("project/lang/en.json")
	if err != nil {
		return nil, err
	}
	out[data.Folder+"lang/en.json"] = words
	for name, from := range files {
		t, err := template.New(from).Funcs(template.FuncMap{"json": quoted}).ParseFS(projectFiles, "project/"+from)
		if err != nil {
			return nil, err
		}
		var buf bytes.Buffer
		if err := t.Execute(&buf, data); err != nil {
			return nil, err
		}
		out[name] = buf.Bytes()
	}
	if _, err := ParseManifest(out[manifest]); err != nil {
		return nil, err
	}
	if !p.Python {
		var err error
		if out["main.go"], err = format.Source(out["main.go"]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// quoted is a string of JSON, Go and Python all at once.
func quoted(s string) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	err := enc.Encode(s)
	return strings.TrimSpace(buf.String()), err
}
