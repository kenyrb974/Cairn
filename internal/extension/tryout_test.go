package extension

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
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

	// A form, and the page that follows it.
	note := func(text string) func(*Tryout) {
		return func(try *Tryout) {
			try.Page, try.Form, try.Values = "notes", "add", map[string]string{"about": "other", "text": text}
		}
	}
	r = tryArchive(t, raw, note("Bonjour"))
	if len(r.Steps) != 2 || r.Failed() != 0 || r.Steps[0].Note == "" || !strings.Contains(fmt.Sprint(r.Steps[1].View), "Bonjour") {
		t.Errorf("form: %+v", r.Steps)
	}
	for text, want := range map[string]string{"": "refusé par Cairn : text", "ab": "refusé par l'extension : text"} {
		if r = tryArchive(t, raw, note(text)); len(r.Steps) != 1 || !strings.Contains(r.Steps[0].Err, want) {
			t.Errorf("%q: %+v", text, r.Steps)
		}
	}
	if r = tryArchive(t, raw, note("Bonjour"), func(try *Tryout) { try.Values["color"] = "red" }); !strings.Contains(r.Steps[0].Err, "color") {
		t.Errorf("unknown field: %+v", r.Steps)
	}
	// The work that a form starts is followed to its end.
	r = tryArchive(t, raw, func(try *Tryout) {
		try.Form, try.Values = "report", map[string]string{"which": "all"}
	})
	if len(r.Steps) != 3 || r.Failed() != 0 || r.Steps[1].Kind != "job" || r.Steps[1].Note == "" {
		t.Errorf("work of a form: %+v", r.Steps)
	}
	if r = tryArchive(t, raw, func(try *Tryout) { try.Job, try.API = "report", "summary" }); len(r.Steps) != 2 || r.Steps[0].Kind != "job" || r.Steps[1].Kind != "api" {
		t.Errorf("a work and the API: %+v", r.Steps)
	}
	for _, edit := range []func(*Tryout){func(try *Tryout) { try.Job = "nope" }, func(try *Tryout) { try.Job, try.JobArgs = "report", "{" }, func(try *Tryout) { try.Form = "nope" }} {
		if r = tryArchive(t, raw, edit); r.Failed() != 1 {
			t.Errorf("accepted: %+v", r.Steps)
		}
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
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, rest)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, rest), body, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	_, raw, _, err := Pack(dir)
	if err != nil {
		t.Fatal(err)
	}
	for lang, want := range map[string]string{"fr": "Suspendus", "en": "Suspended"} {
		r := tryArchive(t, raw, func(x *Tryout) { x.Lang = lang })
		if out, _ := json.Marshal(r.Steps); len(r.Steps) != 2 || r.Failed() != 0 || !strings.Contains(string(out), want) {
			t.Errorf("%s: %+v", lang, r)
		}
		if said := strings.Join(r.Log, "\n"); strings.Contains(said, "translation") {
			t.Errorf("%s: %s", lang, said)
		}
	}
}

// Every text of the first extension and of the example has its translation.
func TestExamplesTranslated(t *testing.T) {
	example := "../../examples/cairn-extension-example/"
	for dir, x := range map[string]struct {
		files []string
		call  string
	}{
		"project/": {[]string{"main.go.tmpl", "main.py.tmpl"}, `tr\(`},
		example:    {[]string{"main.go"}, `(?:tr\(|text\([a-z]+\.Lang, )`},
	} {
		raw, err := os.ReadFile(dir + "lang/en.json")
		if err != nil {
			t.Fatal(err)
		}
		var en map[string]string
		if err := json.Unmarshal(raw, &en); err != nil {
			t.Fatal(err)
		}
		used := map[string]bool{}
		for _, name := range x.files {
			src, err := os.ReadFile(dir + name)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range regexp.MustCompile(x.call+`("(?:[^"\\]|\\.)*")`).FindAllSubmatch(src, -1) {
				text, err := strconv.Unquote(string(m[1]))
				if err != nil {
					t.Fatal(err)
				}
				used[text] = true
				if en[text] == "" {
					t.Errorf("%s%s: %q has no translation", dir, name, text)
				}
			}
		}
		for text := range en {
			if !used[text] {
				t.Errorf("%slang/en.json: %q is not used", dir, text)
			}
		}
	}
}
