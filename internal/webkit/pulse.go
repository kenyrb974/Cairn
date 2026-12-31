package webkit

import (
	"context"
	"sync"
	"time"
)

// Pulse tells whether the database answers, so that a page says so at once
// instead of waiting for each of its readings in turn.
type Pulse struct {
	Ping func(context.Context) error

	mu    sync.Mutex
	until time.Time // err holds until then
	err   error
}

const (
	pulseWait = 3 * time.Second // how long the database has to answer
	pulseKeep = 2 * time.Second // how long its answer holds
)

// PulseOf asks a store that knows how to answer, nil for the others.
func PulseOf(st any) *Pulse {
	if p, ok := st.(interface{ Ping(context.Context) error }); ok {
		return &Pulse{Ping: p.Ping}
	}
	return nil
}

// Check gives the error of the database, nil when it answers. Visitors who
// come together share one question.
func (p *Pulse) Check(ctx context.Context) error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Now().Before(p.until) {
		return p.err
	}
	// One visitor leaving must not fail it for the others.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pulseWait)
	defer cancel()
	p.err = p.Ping(ctx)
	p.until = time.Now().Add(pulseKeep)
	return p.err
}
