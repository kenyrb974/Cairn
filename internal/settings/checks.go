package settings

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/probe"
	"github.com/kenyrb974/cairn/internal/status"
	"github.com/kenyrb974/cairn/internal/store"
)

// checkPrefix starts the key of an address to look at; its ID follows.
const checkPrefix = "check:"

// Check is an address to look at, as it was saved.
type Check struct {
	probe.Check
	Meta store.Setting
}

var ErrManyChecks = UserError("200 adresses surveillées au plus.") // probe.MaxChecks

func (st *State) checks(list []store.Setting, bad func(string, error)) {
	for _, v := range list {
		id, ok := strings.CutPrefix(v.Key, checkPrefix)
		if !ok {
			continue
		}
		c := Check{Meta: v}
		err := json.Unmarshal([]byte(v.Value), &c.Check)
		if err == nil {
			err = c.Clean()
		}
		if err != nil {
			bad(v.Key, err)
			continue
		}
		c.ID = id
		st.Checks = append(st.Checks, c)
	}
	slices.SortFunc(st.Checks, func(a, b Check) int { return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID)) })
}

// Check finds one of them.
func (st *State) Check(id string) (Check, bool) {
	i := slices.IndexFunc(st.Checks, func(c Check) bool { return c.ID == id })
	if i < 0 {
		return Check{}, false
	}
	return st.Checks[i], true
}

// SaveCheck adds an address, or replaces the one with that ID.
func (m *Manager) SaveCheck(ctx context.Context, c probe.Check, version int, by string) error {
	if err := c.Clean(); err != nil {
		return UserError(err.Error())
	}
	if c.ID == "" {
		if len(m.State().Checks) >= probe.MaxChecks {
			return ErrManyChecks
		}
		c.ID = status.NewID()
	}
	return m.save(ctx, checkPrefix+c.ID, c, nil, version, by)
}

func (m *Manager) RemoveCheck(ctx context.Context, id string) error {
	return m.Remove(ctx, checkPrefix+id)
}
