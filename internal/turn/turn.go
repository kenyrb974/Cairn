// Package turn lets one action or task at a time touch the connected
// systems, in this process and among all those of the same database: two
// consoles, or a console and `cairn tasks run`.
package turn

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/webkit"
)

// Lock is what the actions, the tasks and the long operations share. A
// *sync.Mutex is one, for a single process.
type Lock interface {
	TryLock() bool
	Unlock()
}

// Wait takes the lock as soon as it is free; false when ctx ended first.
func Wait(ctx context.Context, l Lock) bool {
	for ctx.Err() == nil {
		if l.TryLock() {
			return true
		}
		select {
		case <-ctx.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
	return false
}

// Place is implemented by the stores that several processes share. A place
// that gives no sign for a while is free again.
type Place interface {
	HoldAction(ctx context.Context, who, host string) (ok bool, holder string, err error)
	ReleaseAction(ctx context.Context, who string) error
}

// Shared is a Lock over a Place.
//
// When the place cannot be read, it is a lock of this process alone: an
// action writes its intent in the same database first, so nothing is done
// without it, and reading the systems must go on.
type Shared struct {
	Place Place         // nil: the store has a single user
	Beat  time.Duration // between two signs of life
	Logf  func(format string, args ...any)

	mu   sync.Mutex
	who  string
	stop context.CancelFunc
	done chan struct{}
}

const callTimeout = 5 * time.Second

func (l *Shared) TryLock() bool {
	if !l.mu.TryLock() {
		return false
	}
	if l.Place == nil {
		return true
	}
	who := webkit.Token()[:16]
	if !l.hold(who) {
		l.mu.Unlock()
		return false
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	l.who, l.stop, l.done = who, stop, done
	go func() {
		defer close(done)
		t := time.NewTicker(l.Beat)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if !l.hold(who) {
					l.Logf("un autre Cairn a pu agir pendant que la base ne répondait pas ici")
				}
			}
		}
	}()
	return true
}

func (l *Shared) hold(who string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	host, _ := os.Hostname()
	ok, _, err := l.Place.HoldAction(ctx, who, host)
	if err != nil {
		l.Logf("verrou des actions illisible, il ne vaut que pour ce Cairn : %v", err)
		return true
	}
	return ok
}

func (l *Shared) Unlock() {
	if l.Place != nil {
		l.stop()
		<-l.done // a late sign of life would take the place again
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		if err := l.Place.ReleaseAction(ctx, l.who); err != nil {
			l.Logf("verrou des actions non libéré, il le sera tout seul : %v", err)
		}
		cancel()
	}
	l.mu.Unlock()
}
