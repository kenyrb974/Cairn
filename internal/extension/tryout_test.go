package extension

import (
	"bytes"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/extension/sandbox"
)

func TestProjectFiles(t *testing.T) {
	odd := `L'"outil" <b> \ {{.ID}}`
	for _, p := range []Project{
		{ID: "org.example.one", Author: "Moi", License: "MIT"},
		{ID: "org.example.one", Author: odd, Name: odd, Description: odd, License: "MIT", Portal: true},
		{ID: "org.example.one", Author: "Moi", License: "MIT", Name: strings.Repeat("é", 60), Portal: true, Python: true},
	} {
		files, err := p.Files("v1.2.3")
		if err != nil {
			t.Fatalf("%+v: %v", p, err)
		}
		folder := ""
		if p.Python {
			folder = "extension/"
		} else if f, err := parser.ParseFile(token.NewFileSet(), "main.go", files["main.go"], 0); err != nil || f.Name.Name != "main" {
			t.Errorf("main.go: %v", err)
		} else if !bytes.Contains(files["LISEZMOI.md"], []byte("cairn@v1.2.3")) {
			t.Error("the guide does not name the version of the SDK")
		}
		m, err := ParseManifest(files[folder+ManifestFile])
		if err != nil {
			t.Fatal(err)
		}
		if m.ID != p.ID || p.Name != "" && m.Name != p.Name || slices.Contains(m.Permissions, PermPortal) != p.Portal {
			t.Errorf("manifest: %+v", m)
		}
	}
	for _, p := range []Project{{ID: "one", Author: "Moi", License: "MIT"}, {ID: "org.example.one", License: "MIT"}} {
		if _, err := p.Files("dev"); err == nil {
			t.Errorf("%+v accepted", p)
		}
	}
}

func tryArchive(t *testing.T, raw []byte, edit ...func(*Tryout)) *TryResult {
	t.Helper()
	try := Tryout{Archive: raw, Version: "0.3.0", Lang: "fr"}
	for _, f := range edit {
		f(&try)
	}
	r, err := try.Run(t.Context())
	if err != nil {
		t.Fatalf("%v\n%+v", err, r)
	}
	return r
}

func TestTryout(t *testing.T) {
	needSandbox(t)
	t.Parallel()
	raw, _ := packExample(t, "cairn-extension-example")
	r := tryArchive(t, raw, func(try *Tryout) { try.Config = map[string]string{"max_suspended": "0"} })
	var got []string
	for _, s := range r.Steps {
		got = append(got, strings.TrimSpace(s.Kind+" "+s.Name+" "+s.Err))
	}
	if want := []string{"page", "page notes", "page servers", "page history", "page permissions", "widget", "widget neighbours", "portal", "portal contact", "home", "task check"}; !slices.Equal(got, want) {
		t.Errorf("tried %q, expected %q", got, want)
	}
	if len(r.Log) == 0 || r.Confinement == "" {
		t.Errorf("result: %+v", r)
	}
	r = tryArchive(t, raw, func(try *Tryout) { try.Page = "servers?sort=name" })
	if len(r.Steps) != 1 || r.Steps[0].View == nil {
		t.Errorf("one page: %+v", r.Steps)
	}

	// What Cairn refuses is said, not hidden.
	r = tryArchive(t, probeArchive(t, ""), func(try *Tryout) { try.Page = "bad" })
	if r.Failed() != 1 || r.Steps[0].Err == "" {
		t.Errorf("a page that is not valid: %+v", r.Steps)
	}
}

func TestTryoutNotStarting(t *testing.T) {
	needSandbox(t)
	t.Parallel()
	r, err := Tryout{Archive: probeArchive(t, "exit"), Version: "0.3.0", Lang: "fr"}.Run(t.Context())
	if err == nil || !strings.Contains(err.Error(), "ne démarre pas") || r == nil || len(r.Log) == 0 {
		t.Errorf("%v %+v", err, r)
	}
}

func TestPythonProject(t *testing.T) {
	needSandbox(t)
	if _, _, err := sandbox.Interpreter("python3"); err != nil {
		t.Skip("no python3 here")
	}
	t.Parallel()
	files, err := Project{ID: "org.example.one", Author: "Moi", License: "MIT", Portal: true, Python: true}.Files("dev")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, body := range files {
		if rest, ok := strings.CutPrefix(name, "extension/"); ok {
			if err := os.WriteFile(filepath.Join(dir, rest), body, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	_, raw, _, err := Pack(dir)
	if err != nil {
		t.Fatal(err)
	}
	if r := tryArchive(t, raw); len(r.Steps) != 2 || r.Failed() != 0 {
		t.Errorf("%+v", r)
	}
}
