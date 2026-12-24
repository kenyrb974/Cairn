// Package agentdocs checks the instructions written for AI agents:
// AGENTS.md, the skills in .agents/skills and their pointers in
// .claude/skills. It holds no code, only this test.
package agentdocs

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const root = "../.."

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, path))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// split returns the front matter and the body of a SKILL.md.
func split(t *testing.T, path string) (head, body string) {
	t.Helper()
	rest, ok := strings.CutPrefix(read(t, path), "---\n")
	if !ok {
		t.Fatalf("%s: must start with ---", path)
	}
	head, body, ok = strings.Cut(rest, "\n---\n")
	if !ok {
		t.Fatalf("%s: front matter is not closed", path)
	}
	return head, body
}

func skills(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, dir))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}

var (
	headRe = regexp.MustCompile(`^name: (\S+)\ndescription: (.+)$`)
	codeRe = regexp.MustCompile("`([^`\n]+)`")
	// A repository path: starts with a versioned folder, or is a file at
	// the root. Placeholders (<nom>) and globs are not paths.
	pathRe = regexp.MustCompile(`^((adapters|cmd|deploy|docs|internal|testdata|\.agents|\.claude|\.github)(/[\w.-]+)*/?|[\w.-]+\.(md|json)|Dockerfile|go\.mod|start\.bat)$`)
)

// Files named on purpose although git ignores them or they do not exist.
var absent = map[string]bool{
	"cairn.json": true, "tasks.json": true, "finance.json": true, // local configuration
	"deploy/cairn.env":     true, // local secrets
	"cairn-extension.json": true, // in the folder of each extension
	"internal/audit/":      true, // cited as missing from the code
}

func TestAgentDocs(t *testing.T) {
	agents := read(t, "AGENTS.md")
	names := skills(t, ".agents/skills")
	if len(names) == 0 {
		t.Fatal("no skill found")
	}
	docs := map[string]string{"AGENTS.md": agents}
	for _, n := range names {
		path := ".agents/skills/" + n + "/SKILL.md"
		head, body := split(t, path)
		docs[path] = body
		m := headRe.FindStringSubmatch(head)
		switch {
		case m == nil:
			t.Errorf("%s: the front matter must be one name line and one description line", path)
		case m[1] != n:
			t.Errorf("%s: name %q, want the folder name", path, m[1])
		case len([]rune(m[2])) > 1024:
			t.Errorf("%s: description longer than 1024 characters", path)
		case strings.Contains(m[2], ": "):
			t.Errorf("%s: \": \" in the description is not valid YAML without quotes", path)
		}
		if !strings.Contains(agents, "`"+n+"`") {
			t.Errorf("AGENTS.md does not mention %s", n)
		}
		pointer := ".claude/skills/" + n + "/SKILL.md"
		phead, pbody := split(t, pointer)
		if phead != head {
			t.Errorf("%s: front matter differs from %s", pointer, path)
		}
		if !strings.Contains(pbody, "`"+path+"`") {
			t.Errorf("%s: does not point to %s", pointer, path)
		}
	}
	if got := skills(t, ".claude/skills"); strings.Join(got, " ") != strings.Join(names, " ") {
		t.Errorf(".claude/skills = %v, want %v", got, names)
	}
	if strings.TrimSpace(read(t, "CLAUDE.md")) != "@AGENTS.md" {
		t.Error("CLAUDE.md must only import AGENTS.md")
	}

	// Every repository path cited must exist.
	for doc, text := range docs {
		for _, m := range codeRe.FindAllStringSubmatch(text, -1) {
			c := m[1]
			if absent[c] || !pathRe.MatchString(c) {
				continue
			}
			if _, err := os.Stat(filepath.Join(root, c)); err != nil {
				t.Errorf("%s: %s does not exist", doc, c)
			}
		}
	}
}
