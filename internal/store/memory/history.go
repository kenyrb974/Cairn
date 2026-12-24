package memory

import (
	"context"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

func (s *Store) InventoryAt(_ context.Context, t time.Time) (*core.Inventory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var before, oldest *core.Inventory
	for _, inv := range s.invs {
		if oldest == nil || inv.CollectedAt.Before(oldest.CollectedAt) {
			oldest = inv
		}
		if !inv.CollectedAt.After(t) && (before == nil || inv.CollectedAt.After(before.CollectedAt)) {
			before = inv
		}
	}
	switch {
	case before != nil:
		return before, nil
	case oldest != nil:
		return oldest, nil
	}
	return nil, store.ErrNotFound
}
