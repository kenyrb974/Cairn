package extension

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// Rights of the team inside an extension. The extension names them, an
// administrator gives them to roles, and Cairn tells the extension which
// ones the person holds. They open nothing in Cairn itself.

func (m *Manifest) hasRight(name string) bool {
	return slices.ContainsFunc(m.Rights, func(x RightDecl) bool { return x.Name == name })
}

// SetRights replaces the roles that hold each right of an extension.
func (a *Admin) SetRights(ctx context.Context, actor, id string, roles map[string][]string) error {
	clean := map[string][]string{}
	var detail []string
	for _, name := range slices.Sorted(maps.Keys(roles)) {
		if len(roles[name]) == 0 {
			continue
		}
		list, err := store.CheckRoles(roles[name])
		if err != nil {
			return err
		}
		clean[name] = list
		detail = append(detail, name+" : "+strings.Join(list, ", "))
	}
	if len(detail) == 0 {
		detail = []string{"administrateurs seulement"}
	}
	return a.audited(ctx, actor, "rights", id, cut(strings.Join(detail, " ; "), 300), func() error {
		_, err := change(ctx, a.Store, id, func(e *store.Extension) error {
			m, err := ManifestOf(*e, e.Version)
			if err != nil {
				return err
			}
			for name := range clean {
				if !m.hasRight(name) {
					return fmt.Errorf("droit %q inconnu", cut(name, 60))
				}
			}
			e.Rights = clean
			return nil
		})
		return err
	})
}

// Held lists the rights that roles give in an extension.
func (sc *Screen) Held(roles []string) []string {
	out := []string{}
	for _, x := range sc.Rights {
		if slices.Contains(roles, store.RoleAdmin) || slices.ContainsFunc(sc.Roles[x.Name], func(r string) bool { return slices.Contains(roles, r) }) {
			out = append(out, x.Name)
		}
	}
	return out
}

// Opens tells whether someone with these rights may open a page. A tab also
// needs what the page it is under does.
func (sc *Screen) Opens(path string, held []string) bool {
	return !slices.ContainsFunc(sc.Pages, func(p PageDecl) bool {
		return (path == p.Path || strings.HasPrefix(path, p.Path+"/")) &&
			(p.Right != "" && !slices.Contains(held, p.Right) || p.Under != "" && p.Under != "/" && !sc.Opens(p.Under, held))
	})
}

// Tabs gives the entry of the menu a path belongs to, "" being the main page,
// and the pages shown as tabs with it, that entry first. None without two.
func (sc *Screen) Tabs(path string, held []string) (entry string, tabs []PageDecl) {
	for _, p := range sc.Pages {
		if len(p.Path) >= len(entry) && (path == p.Path || strings.HasPrefix(path, p.Path+"/")) {
			entry = p.Path
		}
	}
	if i := slices.IndexFunc(sc.Pages, func(p PageDecl) bool { return p.Path == entry }); i >= 0 && sc.Pages[i].Under != "" {
		entry = strings.TrimPrefix(sc.Pages[i].Under, "/")
	}
	tabs = []PageDecl{{Label: sc.Menu}}
	for _, p := range sc.Pages {
		switch {
		case p.Path == entry:
			tabs[0] = p
		case p.Under != "" && strings.TrimPrefix(p.Under, "/") == entry && sc.Opens(p.Path, held):
			tabs = append(tabs, p)
		}
	}
	if len(tabs) < 2 {
		tabs = nil
	}
	return entry, tabs
}

// keepForms removes the forms the person may not send.
func (m *Manifest) keepForms(v *protocol.View, held []string) error {
	var err error
	v.Blocks = slices.DeleteFunc(v.Blocks, func(b protocol.Block) bool {
		if b.Type != "form" || b.Form.Right == "" {
			return false
		}
		if !m.hasRight(b.Form.Right) {
			err = errors.Join(err, fmt.Errorf("formulaire %q : le droit %q n'est pas dans rights", b.Form.Name, cut(b.Form.Right, 40)))
		}
		return !slices.Contains(held, b.Form.Right)
	})
	return err
}
