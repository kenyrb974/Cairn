package settings

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/store"
)

// KeyMenu holds what the menu of the console shows (Menu).
const KeyMenu = "menu"

// MaxLinks keeps the menu readable.
const MaxLinks = 10

// MenuKeys are the entries that can be hidden. The dashboard and the
// settings are not among them: one could not come back.
var MenuKeys = []string{
	"anomalies", "changes", "runbooks", "assistant", "search",
	"customers", "growth", "churn", "services", "tickets", "status", "notices", "incidents", "sla", "portal",
	"finance", "machines", "offers", "prices", "simulation", "cash", "monthly", "invoices", "debtors", "controls", "payables", "contributions", "ledger", "settlements", "bank",
	"infrastructure", "capacity", "needs", "emptying", "performance", "stops", "agents", "logs",
	"servers", "transfers", "backups",
	"network", "expiry", "checks", "cloudflare", "addresses", "netguard",
	"automations", "users", "audit", "sources", "extensions", "tokens", "api", "health", "selfbackup",
}

// Menu arranges the menu of the console. It is comfort, not protection: a
// hidden page still answers to those whose role allows it.
type Menu struct {
	Hidden []string   `json:"hidden,omitempty"` // MenuKeys
	Links  []MenuLink `json:"links,omitempty"`  // to the other tools of the team
}

type MenuLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

var (
	ErrMenuKey   = UserError("Une page à cacher est inconnue.")
	ErrMenuLinks = UserError("Dix liens au plus.")
	ErrMenuLabel = UserError("Un lien a besoin d'un nom de 30 caractères au plus.")
	ErrMenuURL   = UserError("L'adresse d'un lien commence par https:// ou http://, sans identifiant ni mot de passe.")
)

func (n *Menu) Validate() error {
	for _, k := range n.Hidden {
		if !slices.Contains(MenuKeys, k) {
			return ErrMenuKey
		}
	}
	if len(n.Links) > MaxLinks {
		return ErrMenuLinks
	}
	for i := range n.Links {
		l := &n.Links[i]
		l.Label, l.URL = strings.TrimSpace(l.Label), strings.TrimSpace(l.URL)
		if l.Label == "" || utf8.RuneCountInString(l.Label) > 30 || strings.ContainsFunc(l.Label, func(r rune) bool { return !unicode.IsPrint(r) }) {
			return ErrMenuLabel
		}
		u, err := url.Parse(l.URL)
		if err != nil || u.Host == "" || u.User != nil || u.Scheme != "https" && u.Scheme != "http" || len(l.URL) > 500 {
			return ErrMenuURL
		}
	}
	return nil
}

func (st *State) menu(set map[string]store.Setting, bad func(string, error)) {
	v, ok := set[KeyMenu]
	if !ok {
		return
	}
	st.MenuMeta = v
	var n Menu
	err := json.Unmarshal([]byte(v.Value), &n)
	if err == nil {
		// An entry of a newer Cairn must not spoil the rest after a way back.
		n.Hidden = slices.DeleteFunc(n.Hidden, func(k string) bool { return !slices.Contains(MenuKeys, k) })
		err = n.Validate()
	}
	if err != nil {
		bad(KeyMenu, err)
		return
	}
	st.Menu = &n
}

// SaveMenu replaces the menu, even that of the distribution.
func (m *Manager) SaveMenu(ctx context.Context, n Menu, version int, by string) error {
	if err := n.Validate(); err != nil {
		return err
	}
	return m.save(ctx, KeyMenu, n, nil, version, by)
}
