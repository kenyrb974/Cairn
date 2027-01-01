package webkit

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPulse(t *testing.T) {
	var asked atomic.Int32
	down := errors.New("down")
	p := &Pulse{Ping: func(ctx context.Context) error {
		asked.Add(1)
		if _, ok := ctx.Deadline(); !ok || ctx.Err() != nil {
			t.Error("the question has no limit of its own")
		}
		return down
	}}
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if err := p.Check(gone); err != down {
				t.Errorf("got %v", err)
			}
		})
	}
	wg.Wait()
	if n := asked.Load(); n != 1 {
		t.Errorf("asked %d times for visitors who came together", n)
	}
	p.until = time.Time{}
	p.Ping = func(context.Context) error { return nil }
	if err := p.Check(context.Background()); err != nil {
		t.Errorf("not seen back: %v", err)
	}
}
