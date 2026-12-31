package agentdocs

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"
)

var (
	linkRe    = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	schemeRe  = regexp.MustCompile(`^[a-z]+:`)
	headingRe = regexp.MustCompile(`^#{1,6} (.+)$`)
)

// anchor is the name GitHub gives to a heading.
func anchor(heading string) string {
	heading = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`).ReplaceAllString(heading, "$1")
	heading = strings.ToLower(strings.TrimSpace(strings.ReplaceAll(heading, "&nbsp;", "")))
	return strings.Map(func(r rune) rune {
		switch {
		case r == ' ':
			return '-'
		case r == '-', r == '_', unicode.IsLetter(r), unicode.IsDigit(r):
			return r
		}
		return -1
	}, heading)
}

// prose calls f with each line outside code blocks.
func prose(text string, f func(n int, line string)) {
	code := false
	for i, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			code = !code
		} else if !code {
			f(i+1, line)
		}
	}
}

// Every link from a document to a file of the repository must lead
// somewhere, down to the heading.
func TestDocLinks(t *testing.T) {
	var docs []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.HasSuffix(p, ".md") {
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			docs = append(docs, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	anchors := map[string]map[string]bool{}
	for _, doc := range docs {
		anchors[doc] = map[string]bool{}
		prose(read(t, doc), func(_ int, line string) {
			if m := headingRe.FindStringSubmatch(line); m != nil {
				anchors[doc][anchor(m[1])] = true
			}
		})
	}
	links := 0
	for _, doc := range docs {
		prose(read(t, doc), func(n int, line string) {
			for _, m := range linkRe.FindAllStringSubmatch(line, -1) {
				if schemeRe.MatchString(m[1]) {
					continue
				}
				links++
				file, frag, _ := strings.Cut(m[1], "#")
				target := doc
				if file != "" {
					target = path.Join(path.Dir(doc), file)
				}
				if _, err := os.Stat(filepath.Join(root, target)); err != nil {
					t.Errorf("%s:%d: %s does not exist", doc, n, m[1])
				} else if known, ok := anchors[target]; ok && frag != "" && !known[frag] {
					t.Errorf("%s:%d: %s: no such heading", doc, n, m[1])
				}
			}
		})
	}
	if links < 50 {
		t.Errorf("only %d links found: the search is broken", links)
	}
}
