package web

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestSettingsInEnglish reads the French sentences written in the code of
// the configuration, which no template shows.
func TestSettingsInEnglish(t *testing.T) {
	files, _ := filepath.Glob("settings*.go")
	more, _ := filepath.Glob("../settings/*.go")
	typed, _ := filepath.Glob("manual*.go")
	files = append(append(files, typed...), "selfbackup.go")
	c := catalogs["en"]
	for _, path := range append(files, more...) {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			s, _ := strconv.Unquote(lit.Value)
			sample := strings.NewReplacer("%d", "3", "%s", "x").Replace(s)
			// Paths, log lines and audit details stay as they are.
			if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "http") || strings.HasPrefix(s, "web: ") || strings.HasPrefix(s, ", ") || strings.HasSuffix(s, " : ") || strings.HasSuffix(s, " ") {
				return true
			}
			if isFrench(s) && c.text(sample) == sample {
				t.Errorf("%s: no English for %q", path, s)
			}
			return true
		})
	}
}
