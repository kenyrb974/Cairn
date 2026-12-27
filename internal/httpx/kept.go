package httpx

import (
	"context"
	"sync"
	"time"
)

// No billing system or panel read here tells what changed since a date.
// What can be saved is the lists that seldom change: a routine reading
// asks how many objects there are, and reads the list again when that
// number moved, or once an hour. Anything a person asks for, and any
// reading before an action, is always whole.

type routineKey struct{}

// Routine marks a reading that comes back every few minutes.
func Routine(ctx context.Context) context.Context {
	return context.WithValue(ctx, routineKey{}, true)
}

// IsRoutine tells whether ctx comes from Routine.
func IsRoutine(ctx context.Context) bool { v, _ := ctx.Value(routineKey{}).(bool); return v }

// KeptFor is how old a list may be in a routine reading.
const KeptFor = time.Hour

// Kept remembers a list between two readings. The zero value is ready.
type Kept[T any] struct {
	Now func() time.Time // nil: time.Now

	mu    sync.Mutex
	items []T
	at    time.Time
}

// Get returns the list, and whether it comes from memory. The caller must
// not change it.
func (k *Kept[T]) Get(ctx context.Context, count func(context.Context) (int, error), all func(context.Context) ([]T, error)) (items []T, kept bool, err error) {
	now := time.Now
	if k.Now != nil {
		now = k.Now
	}
	k.mu.Lock()
	old, at := k.items, k.at
	k.mu.Unlock()
	if age := now().Sub(at); IsRoutine(ctx) && len(old) > 0 && age >= 0 && age < KeptFor {
		n, err := count(ctx)
		if err != nil {
			return nil, false, err // an outage must show, not hide behind the memory
		}
		if n == len(old) {
			return old, true, nil
		}
	}
	start := now()
	if items, err = all(ctx); err != nil {
		return nil, false, err
	}
	k.mu.Lock()
	k.items, k.at = items, start
	k.mu.Unlock()
	return items, false, nil
}

// Forget makes the next reading whole.
func (k *Kept[T]) Forget() {
	k.mu.Lock()
	k.items, k.at = nil, time.Time{}
	k.mu.Unlock()
}
