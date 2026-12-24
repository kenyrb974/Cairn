package web

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/settings"
)

// A customer typed by hand is found while typing, like any other.
func TestSuggestTypedByHand(t *testing.T) {
	s, _, b := settingsBrowser(t)
	if _, err := s.Settings.SaveCustomer(context.Background(), "", settings.ManualCustomer{Name: "Jean Saisi"}, 0, "keny"); err != nil {
		t.Fatal(err)
	}
	if res, body := b.get("/recherche/suggestions?q=" + url.QueryEscape("jean")); res.StatusCode != 200 || !strings.Contains(body, "Jean Saisi") {
		t.Errorf("%d %s", res.StatusCode, body)
	}
}

// A machine typed by hand is found by its name, its address and its
// customer, its address tells who it serves, and it is gone from the
// suggestions as soon as it is removed.
func TestSearchTypedMachine(t *testing.T) {
	s, _, b := settingsBrowser(t)
	ctx := context.Background()
	jean, err := s.Settings.SaveCustomer(ctx, "", settings.ManualCustomer{Name: "Jean Saisi", Email: "jean@example.org"}, 0, "keny")
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.Settings.SaveMachine(ctx, "", settings.ManualMachine{Name: "VPS Essai", Type: "vps", Address: "198.51.100.7", Customer: core.ManualRef(jean).String()}, 0, "keny")
	if err != nil {
		t.Fatal(err)
	}
	has := func(q, kind, label string) bool {
		for _, i := range suggestFor(t, b, q).Items {
			if i.Kind == kind && i.Label == label {
				return true
			}
		}
		return false
	}
	for _, q := range []string{"VPS", "198.51.100.7", "jean"} {
		if !has(q, "Machine", "VPS Essai") || q != "VPS" && !has(q, "Client", "Jean Saisi") {
			t.Errorf("%q: %+v", q, suggestFor(t, b, q))
		}
		if _, body := b.get("/recherche?q=" + url.QueryEscape(q)); !strings.Contains(body, ">VPS Essai</a>") || q != "VPS" && !strings.Contains(body, "Jean Saisi") {
			t.Errorf("%q: not on the search page", q)
		}
	}
	// Each account sees its part only.
	ix, err := s.indexFor(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := ix.search("jean", false, true, false); len(d.Nodes) != 0 {
		t.Error("an account without customers learns whose machine it is")
	}
	if d := ix.search("198.51.100.7", true, false, false); len(d.Nodes) != 0 || len(d.Holders) != 1 {
		t.Errorf("an account without machines: %+v", d)
	}
	ref := refURL(core.ManualRef(id))
	b.post(machinesPath+"/"+ref+"/modifier", machinesPath+"/"+ref+"/retirer", url.Values{"confirm": {"1"}})
	if has("VPS", "Machine", "VPS Essai") {
		t.Error("still suggested after its removal")
	}
}
