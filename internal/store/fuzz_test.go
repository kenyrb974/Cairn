package store

import "testing"

// What a form shows again is read the same.
func FuzzParseSteps(f *testing.F) {
	for _, s := range []string{"Regarder /machines\nhttps://example.net/a", "a ///example.net", "a  /b /c", "é\u00a0/x"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		a, err := ParseSteps(s)
		if err != nil {
			return
		}
		text := Runbook{Steps: a}.Text()
		b, err := ParseSteps(text)
		if err != nil || (Runbook{Steps: b}).Text() != text {
			t.Errorf("%q read as %q, then as %q (%v)", s, a, b, err)
		}
	})
}
