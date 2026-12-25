package growth

import (
	"context"
	"errors"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

// maxBackfill bounds how far CatchUp looks.
const maxBackfill = 36

// Record saves the marks of an inventory.
func Record(ctx context.Context, st Store, inv *core.Inventory, loc *time.Location) error {
	for _, m := range Marks(inv, loc) {
		if err := st.SaveGrowthMark(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

// CatchUp fills the past months that have no mark from the inventories
// still kept: those from before marks existed, and the ends of month when
// nobody was recording. It never guesses: a month without an inventory
// stays empty.
func CatchUp(ctx context.Context, st Store, h store.InventoryHistory, now time.Time, loc *time.Location) error {
	marks, err := st.GrowthMarks(ctx)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, m := range marks {
		have[m.Month] = true
	}
	local := now.In(loc)
	for i := range maxBackfill {
		start := time.Date(local.Year(), local.Month()-time.Month(i+1), 1, 0, 0, 0, 0, loc)
		if have[MonthKey(start, loc)] {
			continue
		}
		end := start.AddDate(0, 1, 0).Add(-time.Millisecond)
		inv, err := h.InventoryAt(ctx, end)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if inv.CollectedAt.After(end) {
			return nil // the oldest one kept: nothing before
		}
		if inv.CollectedAt.Before(start) {
			continue
		}
		if err := Record(ctx, st, inv, loc); err != nil {
			return err
		}
	}
	return nil
}
