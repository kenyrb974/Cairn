package tenant_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/brand"
	"github.com/kenyrb974/cairn/internal/core"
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

// The themes of a distribution add up with those of the console, which win.
func TestThemesWithDefaults(t *testing.T) {
	a, _ := brand.ThemeOf("arcade").File()
	b, _ := brand.ThemeOf("foret").File()
	d := tenant.Defaults{Theme: a.ID, Themes: []brand.ThemeFile{a}}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (&tenant.Defaults{Theme: "gone", Themes: d.Themes}).Validate(); err == nil {
		t.Error("unknown theme accepted")
	}
	s := tenant.Settings{Themes: []brand.ThemeFile{b}}.With(d)
	if err := s.Validate(); err != nil || len(s.Themes) != 2 || s.Theme != a.ID {
		t.Errorf("%v %+v", err, s)
	}
	if s = s.Without(d); len(s.Themes) != 1 || s.Themes[0] != b || s.Theme != "" {
		t.Errorf("saved with those of the distribution: %+v", s)
	}
	mine := a
	mine.Corners = 12
	if s := (tenant.Settings{Themes: []brand.ThemeFile{mine}}).With(d); len(s.Themes) != 1 || s.Themes[0] != mine {
		t.Errorf("the console must win: %+v", s.Themes)
	}
}

// An extension does not choose who signs in: its customers are only invited,
// and it cannot blur the address of a real one.
func TestExtensionCustomerHasNoAddress(t *testing.T) {
	ref := func(system, instance, id string) core.SourceRef {
		return core.SourceRef{System: system, Instance: instance, ID: id}
	}
	real, theirs := ref("clientxcms", "main", "1"), ref(core.SystemExtension, "com.example.x/billing", "1")
	inv := &core.Inventory{Customers: []core.Customer{{Ref: theirs, Email: "alice@example.net"}, {Ref: real, Email: "alice@example.net"}, {Ref: ref(core.SystemExtension, "com.example.x/billing", "2"), Email: "bob@example.net"}},
		Services: []core.Service{{Ref: ref(core.SystemExtension, "com.example.x/billing", "9"), CustomerID: "1", CustomerEmail: "alice@example.net", Name: "game", Status: core.StatusActive}}}
	ix := tenant.NewIndex(inv, nil, nil)
	if got := ix.CustomerByEmail("alice@example.net"); got != real.String() {
		t.Errorf("alice: %q", got)
	}
	if got := ix.CustomerByEmail("bob@example.net"); got != "" {
		t.Errorf("bob: %q", got)
	}
	for customer, want := range map[string]int{real.String(): 0, theirs.String(): 1} {
		if v, err := ix.View(tenant.Access{Customer: customer, Rights: tenant.OwnerRights()}, time.Now()); err != nil || len(v.Services) != want {
			t.Errorf("%s: %+v, %v", customer, v, err)
		}
	}
}
