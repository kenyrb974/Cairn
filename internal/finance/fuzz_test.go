package finance

import "testing"

func FuzzParseEUR(f *testing.F) {
	for _, s := range []string{"12", "12,50", "1 234,56 €", "-3,10", "--5", "12.-5", "1,234.56", "0,001"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if c, err := ParseEUR(s); err == nil {
			if back, err := ParseEUR(c.String()); err != nil || back != c {
				t.Errorf("%q is %d, shown %q, read again %d (%v)", s, c, c, back, err)
			}
		}
	})
}
