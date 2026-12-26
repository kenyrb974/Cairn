package turn

import (
	"context"
	"errors"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/webkit"
)

// ErrHeld: something else works on the same thing.
var ErrHeld = errors.New("another operation is using it")

// Places is implemented by the stores that several processes share: one
// place per name, free again when its holder gives no sign for a while.
type Places interface {
	HoldPlace(ctx context.Context, name, who, host string) (ok bool, holder string, err error)
	ReleasePlace(ctx context.Context, name, who string) error
}

// Keys reserves things by name, such as a server, for as long as an
// operation works on them. Lock is for the moment of an action on any
// system; a key also covers the hours of a copy.
//
// Unlike Lock, nothing is reserved when the store cannot be read: a long
// operation has no other protection.
type Keys struct {
	Places Places        // nil: the store has a single user
	Beat   time.Duration // between two signs of life
	Logf   func(format string, args ...any)

	mu   sync.Mutex
	mine map[string]bool // of this process
}

// Take reserves all these names, or none: ErrHeld when one is taken. release
// must be called once.
func (k *Keys) Take(ctx context.Context, names ...string) (release func(), err error) {
	names = slices.Compact(slices.Sorted(slices.Values(names)))
	names = slices.DeleteFunc(names, func(n string) bool { return n == "" })
	k.mu.Lock()
	if slices.ContainsFunc(names, func(n string) bool { return k.mine[n] }) {
		k.mu.Unlock()
		return nil, ErrHeld
	}
	if k.mine == nil {
		k.mine = map[string]bool{}
	}
	for _, n := range names {
		k.mine[n] = true
	}
	k.mu.Unlock()
	forget := func() {
		k.mu.Lock()
		defer k.mu.Unlock()
		for _, n := range names {
			delete(k.mine, n)
		}
	}
	if k.Places == nil || len(names) == 0 {
		return sync.OnceFunc(forget), nil
	}

	who := webkit.Token()[:16]
	free := func(list []string) {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), callTimeout)
		defer cancel()
		for _, n := range list {
			if err := k.Places.ReleasePlace(c, n, who); err != nil {
				k.Logf("%s : réservation non libérée, elle le sera toute seule : %v", n, err)
			}
		}
	}
	for i, n := range names {
		ok, err := k.hold(ctx, n, who)
		if err == nil && !ok {
			err = ErrHeld
		}
		if err != nil {
			free(names[:i+1]) // the last one too: its answer may be what was lost
			forget()
			return nil, err
		}
	}
	bctx, stop := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(k.Beat)
		defer t.Stop()
		for {
			select {
			case <-bctx.Done():
				return
			case <-t.C:
			}
			for _, n := range names {
				if ok, err := k.hold(bctx, n, who); err != nil && bctx.Err() == nil {
					k.Logf("%s : réservation non renouvelée : %v", n, err)
				} else if err == nil && !ok {
					k.Logf("%s : un autre Cairn l'a réservé pendant que la base ne répondait pas ici", n)
				}
			}
		}
	}()
	return sync.OnceFunc(func() {
		stop()
		<-done // a late sign of life would take the place again
		free(names)
		forget()
	}), nil
}

func (k *Keys) hold(ctx context.Context, name, who string) (bool, error) {
	c, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	host, _ := os.Hostname()
	ok, _, err := k.Places.HoldPlace(c, name, who, host)
	return ok, err
}
