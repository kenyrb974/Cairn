package httpx

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
)

func TestPages(t *testing.T) {
	list := func(total, per int) func(context.Context, int) ([]int, int, error) {
		return func(_ context.Context, p int) ([]int, int, error) {
			var out []int
			for i := (p - 1) * per; i < min(total, p*per); i++ {
				out = append(out, i)
			}
			return out, (total + per - 1) / per, nil
		}
	}
	for _, total := range []int{0, 1, 10, 11, 95, 1000} {
		got, err := Pages(t.Context(), list(total, 10))
		if err != nil || len(got) != total || !slices.IsSorted(got) {
			t.Errorf("%d objects: %d read, sorted %v, %v", total, len(got), slices.IsSorted(got), err)
		}
	}

	// One page that fails: no list, its own error, and the reading stops.
	broken := errors.New("HTTP 500")
	var calls atomic.Int32
	got, err := Pages(t.Context(), func(ctx context.Context, p int) ([]int, int, error) {
		calls.Add(1)
		if p == 7 {
			return nil, 0, broken
		}
		return list(10000, 10)(ctx, p)
	})
	if got != nil || !errors.Is(err, broken) || calls.Load() > 100 {
		t.Errorf("a page missing: %d objects, %v, %d calls", len(got), err, calls.Load())
	}

	// Objects created during the reading open a new page.
	got, err = Pages(t.Context(), func(ctx context.Context, p int) ([]int, int, error) {
		if p == 1 {
			return list(20, 10)(ctx, p)
		}
		return list(35, 10)(ctx, p)
	})
	if err != nil || len(got) != 35 {
		t.Errorf("a growing list: %d, %v", len(got), err)
	}

	if _, err := Pages(t.Context(), list(maxPages*10+1, 10)); !errors.Is(err, ErrTooManyPages) {
		t.Errorf("endless list: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Each(ctx, 5, func(ctx context.Context, _ int) (int, error) { return 0, ctx.Err() }); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}
