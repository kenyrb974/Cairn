package tenant_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/tenant"
)

func TestCleanShortcuts(t *testing.T) {
	ok, err := tenant.CleanShortcuts([]tenant.Shortcut{{Label: " Boutique ", URL: " https://shop.example.com/a?b=c "}})
	if err != nil || ok[0] != (tenant.Shortcut{Label: "Boutique", URL: "https://shop.example.com/a?b=c"}) {
		t.Errorf("%+v, %v", ok, err)
	}
	for _, bad := range []tenant.Shortcut{
		{Label: "", URL: "https://a.example"}, {Label: strings.Repeat("a", 31), URL: "https://a.example"}, {Label: "a\nb", URL: "https://a.example"},
		{Label: "a", URL: ""}, {Label: "a", URL: "javascript:alert(1)"}, {Label: "a", URL: "http://a.example"}, {Label: "a", URL: "https://u:p@a.example"},
		{Label: "a", URL: "https://a.example/" + strings.Repeat("a", 500)},
	} {
		if _, err := tenant.CleanShortcuts([]tenant.Shortcut{bad}); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	if _, err := tenant.CleanShortcuts(make([]tenant.Shortcut, 11)); err == nil {
		t.Error("eleven accepted")
	}
}

// What the console never chose, or chose like the distribution, follows it.
func TestSettingsWithDefaults(t *testing.T) {
	d := tenant.Defaults{Theme: "arcade", Mode: "dark", Links: []tenant.Shortcut{{Label: "a", URL: "https://a.example"}}}
	if s := (tenant.Settings{}).With(d); s.Theme != "arcade" || s.Mode != "dark" || len(s.Links) != 1 {
		t.Errorf("never chosen: %+v", s)
	}
	if s := (tenant.Settings{}).With(d).Without(d); !reflect.DeepEqual(s, tenant.Settings{}) {
		t.Errorf("not a choice: %+v", s)
	}
	own := tenant.Settings{Theme: "granit", Mode: "auto", Links: []tenant.Shortcut{}}
	if s := own.Without(d).With(d); !reflect.DeepEqual(s, own) {
		t.Errorf("a choice: %+v", s)
	}
}
