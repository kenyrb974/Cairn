package web

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/settings"
)

// The menu: which pages it shows, and links to the other tools of the team.

const menuPath = settingsHome + "/menu"

// menu is the one in force: the console first, then the distribution.
func (s *Server) menu() settings.Menu {
	if s.Settings != nil {
		if m := s.Settings.State().Menu; m != nil {
			return *m
		}
	}
	return s.Distribution.Menu()
}

// menuOf: the links are for the team. A console without accounts, open to
// anyone on the machine, does not show them.
func (s *Server) menuOf(v *viewer) (hidden []string, links []settings.MenuLink) {
	m := s.menu()
	if !v.Anonymous {
		links = m.Links
	}
	return m.Hidden, links
}

type menuChoice struct {
	Key, Label, Desc string
	Shown            bool
}

type menuChoices struct {
	Label string
	Items []menuChoice
}

type menuSettingsData struct {
	Groups  []menuChoices
	Links   []settings.MenuLink // with empty lines to fill
	Version int
	Own     bool // set in the console
	Dist    bool // otherwise a distribution decides
	Error   string
}

func (s *Server) menuSettings(w http.ResponseWriter, r *http.Request) {
	s.showMenu(w, r, http.StatusOK, s.menu(), "")
}

func (s *Server) showMenu(w http.ResponseWriter, r *http.Request, status int, m settings.Menu, problem string) {
	st := s.Settings.State()
	d := menuSettingsData{Version: st.MenuMeta.Version, Own: st.MenuMeta.Key != "", Dist: s.Distribution != nil && s.Distribution.Defaults.Menu != nil, Error: problem}
	for _, g := range menu {
		out := menuChoices{Label: g.Label}
		for _, it := range g.Pages() {
			if slices.Contains(settings.MenuKeys, it.Key) {
				out.Items = append(out.Items, menuChoice{it.Key, it.Label, it.Desc, !slices.Contains(m.Hidden, it.Key)})
			}
		}
		if len(out.Items) > 0 {
			d.Groups = append(d.Groups, out)
		}
	}
	d.Links = slices.Clone(m.Links)
	for i := 0; i < 2 && len(d.Links) < settings.MaxLinks; i++ {
		d.Links = append(d.Links, settings.MenuLink{})
	}
	s.render(w, r, status, "settings_menu", s.settingsView(r, "Menu", d))
}

func (s *Server) menuSave(w http.ResponseWriter, r *http.Request) {
	var m settings.Menu
	shown := r.PostForm["page"]
	for _, k := range settings.MenuKeys {
		if !slices.Contains(shown, k) {
			m.Hidden = append(m.Hidden, k)
		}
	}
	labels, urls := r.PostForm["label"], r.PostForm["url"]
	for i := range min(len(labels), len(urls)) {
		if strings.TrimSpace(labels[i]+urls[i]) != "" {
			m.Links = append(m.Links, settings.MenuLink{Label: labels[i], URL: urls[i]})
		}
	}
	if err := m.Validate(); err != nil {
		s.showMenu(w, r, http.StatusUnprocessableEntity, m, s.settingError(err))
		return
	}
	version := formVersion(r)
	detail := fmt.Sprintf("hidden=%s links=%d", strings.Join(m.Hidden, ","), len(m.Links))
	s.changeSetting(w, r, "settings.menu", "setting:"+settings.KeyMenu, detail, "Menu enregistré.", menuPath, false,
		func(ctx context.Context, actor string) error { return s.Settings.SaveMenu(ctx, m, version, actor) })
}

func (s *Server) menuReset(w http.ResponseWriter, r *http.Request) {
	s.changeSetting(w, r, "settings.remove", "setting:"+settings.KeyMenu, "", "Menu d'origine remis.", menuPath, false,
		func(ctx context.Context, _ string) error { return s.Settings.Remove(ctx, settings.KeyMenu) })
}
