package turn

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type place struct {
	mu    sync.Mutex
	who   string
	beats int
	err   error
}

func (p *place) HoldAction(_ context.Context, who, _ string) (bool, string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return false, "", p.err
	}
	if p.who == "" || p.who == who {
		p.who = who
		p.beats++
		return true, "", nil
	}
	return false, "other", nil
}

func (p *place) ReleaseAction(_ context.Context, who string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.who == who {
		p.who = ""
	}
	return p.err
}

func TestTwoProcesses(t *testing.T) {
	p := &place{}
	one, two := &Shared{Place: p, Beat: 5 * time.Millisecond, Logf: t.Logf}, &Shared{Place: p, Beat: time.Hour, Logf: t.Logf}
	if !one.TryLock() || one.TryLock() || two.TryLock() {
		t.Fatal("not one at a time")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if Wait(ctx, two) {
		t.Fatal("did not wait")
	}
	p.mu.Lock()
	beats := p.beats
	p.mu.Unlock()
	if beats < 2 {
		t.Error("a long action gives no sign of life")
	}
	go func() { time.Sleep(20 * time.Millisecond); one.Unlock() }()
	if !Wait(context.Background(), two) || one.TryLock() {
		t.Error("the second one does not get its turn")
	}
	two.Unlock()
	if p.who != "" {
		t.Error("not released")
	}
}

// Without the database, the lock of the process remains.
func TestPlaceUnreadable(t *testing.T) {
	l := &Shared{Place: &place{err: errors.New("down")}, Beat: time.Hour, Logf: t.Logf}
	if !l.TryLock() || l.TryLock() {
		t.Error("not one at a time in this process")
	}
	l.Unlock()
	alone := &Shared{}
	if !alone.TryLock() || alone.TryLock() {
		t.Error("without a place")
	}
	alone.Unlock()
}
