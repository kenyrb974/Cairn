package memory

import (
	"context"
	"slices"
	"sync"

	"github.com/kenyrb974/cairn/internal/store"
)

type transfers struct {
	trMu sync.Mutex
	list []store.Transfer
}

func (s *transfers) AddTransfer(_ context.Context, t store.Transfer) error {
	s.trMu.Lock()
	defer s.trMu.Unlock()
	for _, x := range s.list {
		if x.Open() && (x.From == t.From || x.From == t.To || x.To == t.From || x.To == t.To) {
			return store.ErrConflict
		}
	}
	s.list = append(s.list, t)
	return nil
}

func (s *transfers) Transfer(_ context.Context, id string) (store.Transfer, error) {
	s.trMu.Lock()
	defer s.trMu.Unlock()
	for _, x := range s.list {
		if x.ID == id {
			return x, nil
		}
	}
	return store.Transfer{}, store.ErrNotFound
}

func (s *transfers) Transfers(_ context.Context, limit int) ([]store.Transfer, error) {
	s.trMu.Lock()
	defer s.trMu.Unlock()
	out := slices.Clone(s.list)
	slices.Reverse(out)
	return out[:min(limit, len(out))], nil
}

func (s *transfers) SaveTransfer(_ context.Context, t store.Transfer) (store.Transfer, error) {
	s.trMu.Lock()
	defer s.trMu.Unlock()
	for i, x := range s.list {
		if x.ID == t.ID && x.Rev == t.Rev {
			t.Rev++
			s.list[i] = t
			return t, nil
		}
	}
	return t, store.ErrConflict
}
