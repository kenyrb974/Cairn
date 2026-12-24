package store

import (
	"context"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// InventoryHistory is implemented by the stores that keep past inventories.
type InventoryHistory interface {
	// InventoryAt returns the newest inventory collected at or before t,
	// else the oldest one kept, else ErrNotFound.
	InventoryAt(ctx context.Context, t time.Time) (*core.Inventory, error)
}
