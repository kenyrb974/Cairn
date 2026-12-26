package mongostore

import "testing"

func TestWritesReachTheDisk(t *testing.T) {
	const host = "mongodb://127.0.0.1:27017/"
	for uri, want := range map[string]struct {
		w       any
		journal bool
	}{
		host:                              {nil, true}, // as many servers as the cluster wants
		host + "?w=majority":              {"majority", true},
		host + "?w=2":                     {2, true},
		host + "?journal=false":           {nil, false}, // an explicit choice stays
		host + "?w=majority&journal=true": {"majority", true},
	} {
		wc := clientOptions(Options{URI: uri}).WriteConcern
		if wc == nil || wc.Journal == nil || *wc.Journal != want.journal || wc.W != want.w {
			t.Errorf("%s: %+v", uri, wc)
		}
	}
}
