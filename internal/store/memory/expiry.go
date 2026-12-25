package memory

import (
	"context"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/store"
)

func (s *Store) Expiries(context.Context) ([]store.Expiry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.expiries), nil
}

func (s *Store) SaveExpiries(_ context.Context, list []store.Expiry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expiries = slices.Clone(list)
	slices.SortFunc(s.expiries, func(a, b store.Expiry) int { return strings.Compare(a.Key, b.Key) })
	return nil
}
