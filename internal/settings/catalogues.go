package settings

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/store"
)

// KeyCatalogues holds the addresses of the extension catalogues. None by
// default: Cairn trusts no list by itself.
const KeyCatalogues = "extension_catalogues"

const maxCatalogues = 5

var ErrCatalogues = UserError("Cinq catalogues au plus, un par ligne : une adresse https:// sans identifiant ni mot de passe, ou github:propriétaire/dépôt/fichier.json.")

// CleanCatalogues checks a list of addresses, without empty lines nor doubles.
func CleanCatalogues(list []string) ([]string, error) {
	var out []string
	for _, a := range list {
		if a = strings.TrimSpace(a); a == "" || slices.Contains(out, a) {
			continue
		}
		if !extension.CheckCatalogueURL(a) {
			return nil, ErrCatalogues
		}
		out = append(out, a)
	}
	if len(out) > maxCatalogues {
		return nil, ErrCatalogues
	}
	return out, nil
}

func (st *State) catalogues(set map[string]store.Setting, bad func(string, error)) {
	v, ok := set[KeyCatalogues]
	if !ok {
		return
	}
	st.CataloguesMeta = v
	var list []string
	err := json.Unmarshal([]byte(v.Value), &list)
	if err == nil {
		st.Catalogues, err = CleanCatalogues(list)
	}
	if err != nil {
		bad(KeyCatalogues, err)
	}
}

// SaveCatalogues replaces the list; an empty one reads nothing.
func (m *Manager) SaveCatalogues(ctx context.Context, list []string, version int, by string) error {
	list, err := CleanCatalogues(list)
	if err != nil {
		return err
	}
	if list == nil {
		list = []string{}
	}
	return m.save(ctx, KeyCatalogues, list, nil, version, by)
}
