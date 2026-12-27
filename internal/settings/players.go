package settings

import (
	"context"
	"encoding/json"

	"github.com/kenyrb974/cairn/internal/store"
)

// KeyPlayers holds whether the players of game servers are counted (Players).
const KeyPlayers = "players"

// Players is off at first: counting them makes Cairn speak to the servers of
// the customers, not only to the panels.
type Players struct {
	Count bool `json:"count"`
	Show  bool `json:"show"` // to each customer, for their own servers
}

func (st *State) players(set map[string]store.Setting, bad func(string, error)) {
	st.Players = Players{}
	v, ok := set[KeyPlayers]
	if !ok {
		return
	}
	st.PlayersMeta = v
	var p Players
	if err := json.Unmarshal([]byte(v.Value), &p); err != nil {
		bad(KeyPlayers, err)
		return
	}
	st.Players = p
}

func (m *Manager) SavePlayers(ctx context.Context, p Players, version int, by string) error {
	return m.save(ctx, KeyPlayers, p, nil, version, by)
}
