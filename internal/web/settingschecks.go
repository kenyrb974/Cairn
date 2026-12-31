package web

import (
	"context"
	"fmt"
	"net/url"
	"slices"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/automate"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
)

// configIssue is a setting that is saved, and does not do what it is there
// for. What was never set up is among the steps of the page instead.
type configIssue struct{ Text, URL string }

// mustHear are the alerts whose silence hides a failure of Cairn's work.
var mustHear = []struct {
	kind alert.Kind
	text string
}{
	{alert.KindSource, "Aucune alerte ne part quand un système ne répond plus."},
	{alert.KindAction, "Aucune alerte ne part quand une action de Cairn échoue."},
	{alert.KindDrift, "Aucune alerte ne part pour une anomalie critique."},
}

// configIssues compares the settings with each other and with the last
// reading. Each area is only looked at for who may open it.
func (s *Server) configIssues(ctx context.Context, v *viewer, st *settings.State, inv *core.Inventory) ([]configIssue, error) {
	var out []configIssue
	add := func(to, format string, args ...any) { out = append(out, configIssue{fmt.Sprintf(format, args...), to}) }

	refused := map[string]bool{}
	if inv != nil {
		for _, x := range inv.Sources {
			refused[x.Name] = !x.OK && !x.Unreachable
		}
	}
	for _, x := range st.Sources {
		if x.Paused || x.Err != nil { // the second is counted among the steps
			continue
		}
		page := sourcesPath + "/" + url.PathEscape(x.Name)
		if refused[x.Name] {
			add(page, "« %s » répond, mais refuse la lecture : vérifie sa clé et ses droits.", x.Name)
		}
		if x.CanRestart() && x.ClientToken == "" && x.ClientTokenEnv == "" {
			add(page, "« %s » n'a pas de clé client : Cairn ne peut ni mesurer ni redémarrer ses serveurs.", x.Name)
		}
	}

	if len(st.AlertConfig().Channels) > 0 {
		for _, k := range mustHear {
			if !s.Alerts.Listening(k.kind) {
				out = append(out, configIssue{k.text, alertsPath})
			}
		}
	}

	if us, ok := s.userStore(); ok && v.CanRead(store.PermUsers) {
		users, err := us.ListUsers(ctx)
		if err != nil {
			return nil, err
		}
		var bare []string
		for _, u := range users {
			if u.DisabledAt == nil && !u.HasTOTP() && u.Can(store.Write(store.PermSettings)) {
				bare = append(bare, u.Name)
			}
		}
		if len(bare) > 0 {
			slices.Sort(bare)
			add("/systeme/comptes", "%d administrateur(s) sans double authentification : %s.", len(bare), shortList(bare, 5))
		}
	}

	if s.Automations != nil && v.CanRead(store.PermAutomations) {
		rules, err := s.Automations.Store.AutomationRules(ctx)
		if err != nil {
			return nil, err
		}
		channels := s.Automations.Channels()
		for _, x := range rules {
			if x.Mode != automate.On || !maySeeRule(v, x) {
				continue
			}
			gone := slices.DeleteFunc(slices.Clone(x.Channels), func(c string) bool { return slices.Contains(channels, c) })
			if len(gone) > 0 {
				add(automationsPath+"/regles/"+url.PathEscape(x.ID), "L'automatisation « %s » écrit sur une alerte qui n'existe plus : %s.", x.Name, shortList(gone, 3))
			}
		}
	}
	return out, nil
}
