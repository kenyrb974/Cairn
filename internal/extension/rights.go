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

// Opens tells whether someone with these rights may open a page.
func (sc *Screen) Opens(path string, held []string) bool {
	return !slices.ContainsFunc(sc.Pages, func(p PageDecl) bool {
		return p.Right != "" && (path == p.Path || strings.HasPrefix(path, p.Path+"/")) && !slices.Contains(held, p.Right)
	})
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
