package assistant

import (
	"testing"
	"unicode/utf8"
)

// The answer of a model is anything: it is shown, bounded, or said unreadable.
func FuzzParse(f *testing.F) {
	for _, s := range []string{`{"resume":"a","causes":[{"titre":"b","confiance":"forte"}],"verifications":["c"],"actions":[{"action":"restart"}]}`,
		"```json\n{\"resume\":[\"a\",1]}\n```", `{"bilan":{"cause":"x","actions":"y"}}`, `{"causes":[null]}`, "}{", "non"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		a := Parse(s, func(s string) string { return s })
		for _, v := range append([]string{a.Summary}, a.Checks...) {
			if utf8.RuneCountInString(v) > maxField+1 || !utf8.ValidString(v) {
				t.Errorf("text %q", v)
			}
		}
		if len(a.Causes) > 5 || len(a.Actions) > 2 || len(a.Checks) > 10 {
			t.Errorf("too much: %+v", a)
		}
	})
}
