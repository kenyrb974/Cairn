package cli

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/sdk/protocol"
)

func TestNewExtension(t *testing.T) {
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := Run(append([]string{"extensions"}, args...), Env{In: strings.NewReader(""), Out: &out, Err: &out, Getenv: func(string) string { return "" }})
		return out.String(), err
	}
	dir := filepath.Join(t.TempDir(), "new")
	for _, bad := range [][]string{{"new", dir}, {"new", dir, "-id", "org.example.one"}, {"new", dir, "-id", "one", "-author", "A"},
		{"new", dir, "-id", "org.example.one", "-author", "A", "-lang", "cobol"}} {
		if _, err := run(bad...); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("a refused project left a folder")
	}
	if out, err := run("new", dir, "-id", "org.example.one", "-author", "A", "-lang", "python"); err != nil {
		t.Fatal(err, out)
	}
	if out, err := run("validate", filepath.Join(dir, "extension")); err != nil || !strings.Contains(out, "org.example.one") {
		t.Errorf("%v\n%s", err, out)
	}
	if _, err := run("new", dir, "-id", "org.example.one", "-author", "A"); err == nil || !strings.Contains(err.Error(), "n'est pas vide") {
		t.Errorf("a folder in use: %v", err)
	}
	if _, err := run("try", filepath.Join(dir, "extension"), "-lang", "de"); err == nil {
		t.Error("unknown language accepted")
	}
}

func TestPrintView(t *testing.T) {
	var out bytes.Buffer
	printView(&out, &protocol.View{Title: "T\x1b[31m", Blocks: []protocol.Block{
		{Type: "text", Text: "one\ttwo\nthree"},
		{Type: "stats", Stats: []protocol.Stat{{Label: "Servers", Value: "3"}}},
		{Type: "table", Columns: []string{"A", "B"}, Rows: make([][]string, 25)},
		{Type: "form", Form: &protocol.Form{Name: "f", Button: "Go", Fields: []protocol.Field{{Label: "L", Type: "text"}}}},
		{Type: "chart", Chart: &protocol.Chart{Title: "C"}}, {Type: "tomorrow", Text: "?"},
	}})
	if s := out.String(); strings.ContainsRune(s, '\x1b') || !strings.Contains(s, "one two three") || !strings.Contains(s, "5 lignes de plus") {
		t.Errorf("%q", s)
	}
}

// After --, what looks like a flag belongs to the extension.
func TestArgumentsAfterDashes(t *testing.T) {
	var got []string
	verbose := false
	commands["echo-test"] = command{name: "echo-test", args: "<words>", setup: func(fs *flag.FlagSet) func(Env) error {
		fs.BoolVar(&verbose, "v", false, "")
		return func(env Env) error { got = env.Args; return nil }
	}}
	defer delete(commands, "echo-test")
	if err := Run([]string{"echo-test", "a", "-v", "b", "--", "-x", "--", "c"}, Env{}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"a", "b", "-x", "--", "c"}; !verbose || !slices.Equal(got, want) {
		t.Errorf("%q, expected %q", got, want)
	}
}
