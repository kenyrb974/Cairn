package web

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/automate"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

func TestConfigIssues(t *testing.T) {
	s, st, _, h := liveServer(t)
	withConsoleSettings(t, s, st)
	withAutomations(t, s, st)
	ctx := context.Background()
	since := time.Now()
	addUser(t, st, "protege", store.RoleAdmin)
	if err := st.SetTOTP(ctx, "protege", "x", &since, nil); err != nil {
		t.Fatal(err)
	}
	for _, x := range []automate.Rule{
		{ID: "a", Name: "Perdue", Trigger: "node_down", Mode: automate.On, Channels: []string{"mail", "ancien"}},
		{ID: "b", Name: "Pause", Trigger: "node_down", Mode: automate.Off, Channels: []string{"ancien"}},
	} {
		if err := st.SaveAutomationRule(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	inv := &core.Inventory{Sources: []core.SourceInfo{{Name: "main"}, {Name: "eu", Unreachable: true}}}
	texts := func(roles ...string) string {
		list, err := s.configIssues(ctx, &viewer{User: store.User{Name: "x", Roles: roles}}, s.Settings.State(), inv)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, x := range list {
			out = append(out, x.Text+" "+x.URL)
		}
		return strings.Join(out, "\n")
	}
	all := texts(store.RoleAdmin)
	hasTexts(t, "issues", all, "« main » répond, mais refuse", "« eu » n'a pas de clé client", "sans double authentification", "« Perdue » écrit sur une alerte qui n'existe plus : ancien", sourcesPath+"/eu")
	// An outage is not a wrong setting, a paused rule sends nothing, and "protege" has a second factor.
	for _, no := range []string{"« eu » répond", "Pause", "protege", "Aucune alerte ne part"} {
		if strings.Contains(all, no) {
			t.Errorf("%q in:\n%s", no, all)
		}
	}
	if some := texts(store.RoleInfra); strings.Contains(some, "double authentification") {
		t.Error("accounts shown to a role that does not read them")
	}

	// Sources in pause are left alone.
	state := *s.Settings.State()
	state.Sources = slices.Clone(state.Sources)
	for i := range state.Sources {
		state.Sources[i].Paused = true
	}
	list, _ := s.configIssues(ctx, &viewer{User: store.User{Name: "x", Roles: []string{store.RoleAdmin}}}, &state, inv)
	for _, x := range list {
		if strings.HasPrefix(x.URL, sourcesPath) {
			t.Errorf("paused: %+v", x)
		}
	}

	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	_, body := b.get(settingsHome)
	hasTexts(t, "page", body, "À corriger", "pas de clé client", automationsPath+"/regles/a")
}
