package web

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/httpx"
)

func TestFailuresInEnglish(t *testing.T) {
	c := catalogs["en"]
	long := errors.Join(errors.New("si les sauvegardes sont sur un stockage S3 à une adresse privée, Pelican refuse de les restaurer : ajoute 10.0.0.5 à system.backups.restore_host_allowlist dans la configuration de Wings, relance Wings, puis recommence (x"),
		&httpx.StatusError{Code: 500, URL: strings.Repeat("u", 300)})
	for in, want := range map[string]string{
		transferError(long): "The panel or the node refused: if the backups are on an S3 store at a private address",
		"Sauvegarde terminée. Anciennes supprimées : 2.": "Backup finished. Old ones deleted: 2.",
	} {
		if got := c.text(in); !strings.HasPrefix(got, want) {
			t.Errorf("text(%q) = %q", in, got)
		}
	}
}

// Every error written in French by a transfer or a connector reaches the
// console: it needs its English text.
func TestFrenchErrorsAreTranslated(t *testing.T) {
	c := catalogs["en"]
	verb := regexp.MustCompile(`%[sdvqwx]`)
	var files []string
	for _, p := range []string{"../transfer/*.go", "../../adapters/*/*.go", "transfer*.go", "exports.go"} {
		l, err := filepath.Glob(p)
		if err != nil || len(l) == 0 {
			t.Fatalf("%s: %v", p, err)
		}
		files = append(files, l...)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		set := token.NewFileSet()
		a, err := parser.ParseFile(set, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(a, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			fn, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || fn.Sel.Name != "New" && fn.Sel.Name != "Errorf" {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			s, _ := strconv.Unquote(lit.Value)
			s = strings.ReplaceAll(verb.ReplaceAllString(s, "7"), "%%", "%")
			if isFrench(s) && isFrench(c.text(s)) {
				t.Errorf("%s: no English for %q", set.Position(lit.Pos()), s)
			}
			return true
		})
	}
}
