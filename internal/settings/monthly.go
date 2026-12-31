package settings

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/kenyrb974/cairn/internal/monthly"
	"github.com/kenyrb974/cairn/internal/store"
)

// KeyMonthly holds what the file of the month contains (monthly.Choice).
const KeyMonthly = "monthly_file"

func (st *State) monthly(set map[string]store.Setting, bad func(string, error)) {
	st.Monthly = monthly.Everything()
	v, ok := set[KeyMonthly]
	if !ok {
		return
	}
	st.MonthlyMeta = v
	var c monthly.Choice
	err := json.Unmarshal([]byte(v.Value), &c)
	if err == nil {
		err = c.Validate()
	}
	if err != nil {
		bad(KeyMonthly, err)
		return
	}
	st.Monthly = c
}

func (m *Manager) SaveMonthly(ctx context.Context, c monthly.Choice, version int, by string) error {
	switch err := c.Validate(); {
	case errors.Is(err, monthly.ErrNothing):
		return UserError("Choisis au moins une partie ou un tableau.")
	case err != nil:
		return UserError("Une partie du dossier est inconnue.")
	}
	return m.save(ctx, KeyMonthly, c, nil, version, by)
}
