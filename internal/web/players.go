package web

import (
	"context"
	"fmt"
	"net/http"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/gamequery"
	"github.com/kenyrb974/cairn/internal/settings"
)

const playersPath = settingsHome + "/joueurs"

func (s *Server) countsPlayers() settings.Players {
	if s.Settings == nil {
		return settings.Players{}
	}
	return s.Settings.State().Players
}

// PlayerMeter counts the players of the servers of the last inventory, while
// an administrator wants it.
func (s *Server) PlayerMeter() core.Meter {
	return &gamequery.Meter{Now: s.Now, Servers: func(ctx context.Context) ([]core.Server, error) {
		if !s.countsPlayers().Count {
			return nil, nil
		}
		inv, _, err := s.loadInventory(ctx)
		if inv == nil {
			return nil, err
		}
		return inv.Servers, err
	}}
}

func (s *Server) playersSave(w http.ResponseWriter, r *http.Request) {
	p := settings.Players{Count: r.PostFormValue("count") != "", Show: r.PostFormValue("show") != ""}
	version := formVersion(r)
	s.changeSetting(w, r, "settings.players", "setting:"+settings.KeyPlayers, fmt.Sprintf("count=%t show=%t", p.Count, p.Show), "Réglage enregistré.", performancePath+"#joueurs", false, func(ctx context.Context, actor string) error {
		return s.Settings.SavePlayers(ctx, p, version, actor)
	})
}
