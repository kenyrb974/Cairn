package cli

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type fakeHolder struct {
	mu  sync.Mutex
	who string
	err error
}

func (f *fakeHolder) Hold(_ context.Context, who, _ string) (bool, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return false, "", f.err
	}
	if f.who == "" {
		f.who = who
	}
	return f.who == who, "host-" + f.who, nil
}

func (f *fakeHolder) Release(_ context.Context, who string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.who == who {
		f.who = ""
	}
	return nil
}

func (f *fakeHolder) set(who string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.who, f.err = who, err
}

func TestDuty(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	f := &fakeHolder{}
	at := func(who string) *duty {
		return &duty{st: f, logf: t.Logf, who: who, host: who, retry: time.Millisecond, beat: time.Millisecond, lost: make(chan struct{})}
	}
	a, b := at("a"), at("b")
	if !a.take(ctx) {
		t.Fatal("alone, and refused")
	}
	short, stop := context.WithTimeout(ctx, 30*time.Millisecond)
	if b.take(short) {
		t.Fatal("two at once")
	}
	stop()

	// The second one starts when the first one ends.
	got := make(chan bool, 1)
	go func() { got <- b.take(ctx) }()
	a.release()
	if !<-got {
		t.Fatal("b never started")
	}

	// A database that does not answer is not a loss; another holder is.
	go b.keep(ctx)
	f.set("b", errors.New("down"))
	select {
	case <-b.lost:
		t.Fatal("an outage ended the work")
	case <-time.After(30 * time.Millisecond):
	}
	f.set("c", nil)
	select {
	case <-b.lost:
	case <-ctx.Done():
		t.Fatal("goes on beside another one")
	}
	b.release()
	if f.who != "c" {
		t.Error("released the place of another one")
	}
	if !(&duty{}).take(ctx) {
		t.Error("a store without a holder must not wait")
	}
}
