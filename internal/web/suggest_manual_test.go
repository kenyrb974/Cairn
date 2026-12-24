package web

import (
	"context"
	"net/url"
	"strings"
	"testing"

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
