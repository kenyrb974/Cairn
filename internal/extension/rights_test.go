package extension

import (
	"slices"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

func TestRightsOfAScreen(t *testing.T) {
	sc := Screen{Rights: []RightDecl{{Name: "see"}, {Name: "sell"}}, Roles: map[string][]string{"see": {store.RoleStaff, store.RoleTech}, "gone": {store.RoleStaff}},
		Pages: []PageDecl{{Path: "open"}, {Path: "orders", Right: "see"}}}
	for name, x := range map[string]struct{ roles, want []string }{
		"admin": {[]string{store.RoleAdmin}, []string{"see", "sell"}},
		"staff": {[]string{store.RoleStaff}, []string{"see"}}, // not one the manifest no longer has
		"other": {[]string{store.RoleCEO}, []string{}},
	} {
		if got := sc.Held(x.roles); !slices.Equal(got, x.want) {
			t.Errorf("%s: %v", name, got)
		}
	}
	for path, want := range map[string]bool{"": true, "open": true, "orders": false, "orders/12": false, "orders-old": true} {
		if sc.Opens(path, nil) != want || !sc.Opens(path, []string{"see"}) {
			t.Errorf("%q", path)
		}
	}
}

func TestFormsWithoutTheirRight(t *testing.T) {
	m := &Manifest{Rights: []RightDecl{{Name: "sell"}}}
	view := func(right string) *protocol.View {
		return &protocol.View{Blocks: []protocol.Block{{Type: "text"}, {Type: "form", Form: &protocol.Form{Name: "f", Right: right}}}}
	}
	for _, x := range []struct {
		right string
		held  []string
		want  int
	}{{"", nil, 2}, {"sell", nil, 1}, {"sell", []string{"sell"}, 2}} {
		v := view(x.right)
		if err := m.keepForms(v, x.held); err != nil || len(v.Blocks) != x.want {
			t.Errorf("%+v: %d blocks, %v", x, len(v.Blocks), err)
		}
	}
	if err := m.keepForms(view("typo"), nil); err == nil || !strings.Contains(err.Error(), "typo") {
		t.Errorf("undeclared right: %v", err)
	}
}
