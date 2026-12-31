package httpx

import (
	"context"
	"errors"
	"slices"
	"sync"
)

// atOnce is how many pages of one list are asked for at the same time: a
// large installation is read a few times faster, and its panel still has
// room for its own users.
const atOnce = 4

// maxPages stops a list that never ends.
const maxPages = 10000

// ErrTooManyPages is returned for a list of more than maxPages pages.
var ErrTooManyPages = errors.New("too many pages")

// Pages reads a numbered list, from page 1 to the last one that the first
// answer gives, and keeps the order. One page that fails fails them all: a
// list with a hole would look like deleted objects.
func Pages[T any](ctx context.Context, get func(ctx context.Context, page int) (items []T, last int, err error)) ([]T, error) {
	first, last, err := get(ctx, 1)
	if err != nil || last <= 1 || len(first) == 0 {
		return first, err
	}
	if last > maxPages {
		return nil, ErrTooManyPages
	}
	rest, err := Each(ctx, last-1, func(ctx context.Context, i int) ([]T, error) {
		items, now, err := get(ctx, i+2)
		if i+2 == last && err == nil {
			// Objects added meanwhile may have opened new pages.
			for p := last + 1; p <= now && len(items) > 0; p++ {
				if p > maxPages {
					return nil, ErrTooManyPages
				}
				more, n, err := get(ctx, p)
				if err != nil {
					return nil, err
				}
				if now = n; len(more) == 0 {
					break
				}
				items = append(items, more...)
			}
		}
		return items, err
	})
	if err != nil {
		return nil, err
	}
	return slices.Concat(append([][]T{first}, rest...)...), nil
}

// Each runs get for 0 to n-1, a few at a time, and returns the results in
// order, or the first error met. The others are then cancelled.
func Each[T any](ctx context.Context, n int, get func(ctx context.Context, i int) (T, error)) ([]T, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	out := make([]T, n)
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(n, atOnce) {
		wg.Go(func() {
			for i := range next {
				v, err := get(ctx, i)
				if err != nil {
					cancel(err)
					return
				}
				out[i] = v
			}
		})
	}
feed:
	for i := range n {
		select {
		case next <- i:
		case <-ctx.Done():
			break feed
		}
	}
	close(next)
	wg.Wait()
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	return out, nil
}

// ErrNoList: the answer is JSON, but not the list that was asked. A proxy or
// a wrong address may say so, and "nothing" would then be a lie.
var ErrNoList = errors.New("the answer holds no list: is this the right address?")

// Listed refuses a list that was not in the answer. An empty one is fine.
func Listed[T any](list []T) error {
	if list == nil {
		return ErrNoList
	}
	return nil
}
