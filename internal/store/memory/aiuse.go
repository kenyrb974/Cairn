package memory

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
)

func (s *Store) AddAIUse(_ context.Context, u store.AIUse) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.aiUses = append(s.aiUses, u)
	return nil
}

func (s *Store) EndAIUse(_ context.Context, id, state string, in, out int, guessed bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.aiUses, func(u store.AIUse) bool { return u.ID == id })
	if i < 0 {
		return store.ErrNotFound
	}
	u := &s.aiUses[i]
	u.State, u.In, u.Out, u.Guessed = state, in, out, guessed
	return nil
}

func (s *Store) AIUses(_ context.Context, limit int) ([]store.AIUse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := slices.Clone(s.aiUses)
	slices.Reverse(out)
	slices.SortStableFunc(out, func(a, b store.AIUse) int { return b.At.Compare(a.At) })
	return out[:min(limit, len(out))], nil
}

func (s *Store) AITotals(_ context.Context, from, to time.Time) ([]store.AITotal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.AITotal
	for _, u := range s.aiUses {
		if u.At.Before(from) || !u.At.Before(to) {
			continue
		}
		i := slices.IndexFunc(out, func(t store.AITotal) bool {
			return t.Account == u.Account && t.Provider == u.Provider && t.Model == u.Model
		})
		if i < 0 {
			i = len(out)
			out = append(out, store.AITotal{Account: u.Account, Provider: u.Provider, Model: u.Model})
		}
		t := &out[i]
		t.Requests, t.In, t.Out = t.Requests+1, t.In+u.In, t.Out+u.Out
		if u.Guessed {
			t.Guessed++
		}
	}
	slices.SortFunc(out, func(a, b store.AITotal) int {
		return cmp.Or(cmp.Compare(a.Account, b.Account), cmp.Compare(a.Provider, b.Provider), cmp.Compare(a.Model, b.Model))
	})
	return out, nil
}
