package transfer

import (
	"strings"
	"testing"
)

func FuzzParseSkip(f *testing.F) {
	for _, s := range []string{"logs\n/cache\n*.log", `plugins\dynmap`, "**", "/**/", "*/*", "[a-", "a/../..", "?*"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		skip, err := ParseSkip(s)
		if err != nil {
			return
		}
		if len(skip) == 1 && skip.Has("server.properties") && skip.Has("world/level.dat") && skip.Has("é") && skip.Has("0") {
			t.Errorf("%q leaves everything aside", s)
		}
		for _, p := range skip {
			if p != strings.TrimSpace(p) { // "/a /": a folder named "a "
				return
			}
		}
		again, err := ParseSkip(strings.Join(skip, "\n"))
		if err != nil || strings.Join(again, "\n") != strings.Join(skip, "\n") {
			t.Errorf("%q read as %q, then as %q (%v)", s, skip, again, err)
		}
	})
}
