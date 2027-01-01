package mask

import (
	"strings"
	"testing"
)

// Whatever the text: nothing crashes, no address of a person is left, and
// the person who asked gets back what they wrote.
func FuzzText(f *testing.F) {
	for _, s := range []string{
		"alice@example.net a dit <bob> bonjour", "password=hunter2 token: abc", "10.0.0.1:25565 et 203.0.113.9, 2001:db8::1", "[09:00:01] <Alice> coucou\n/home/alice/x",
		"FR76 3000 6000 0112 3456 7890 189 tel +33 6 12 34 56 78", "[adresse-1] [secret] aa:bb:cc:dd:ee:ff", "-----BEGIN PRIVATE KEY-----\nMIIE\n-----END PRIVATE KEY-----",
		"https://user:pass@node1.example.net:8080/a?key=zz 7d444840-9dc0-11d1-b245-5ffdce74fad2", "\x1b[31mrouge\x1b[0m §aVert \u200bcache"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 4000 {
			return
		}
		m := New([]Known{{KindUser, "Alice Martin"}, {KindExtra, "projet-x"}})
		out := m.Text(s)
		if v := emailRe.FindString(out); v != "" {
			t.Errorf("an address is left: %q in %q", v, out)
		}
		if strings.Contains(strings.ToLower(out), "alice martin") {
			t.Errorf("a known name is left: %q", out)
		}
		hidden := false
		for _, c := range m.Counts() {
			hidden = hidden || c.Kind == KindSecret || c.Kind == KindChat
		}
		// A mark typed by hand, or the same value in another case, are not
		// given back as they were.
		if back := m.Restore(out); !hidden && !strings.Contains(s, "[") && !strings.EqualFold(back, Clean(s)) {
			t.Errorf("%q came back as %q", Clean(s), back)
		}
		Secrets(s)
		Learn(s)
	})
}
