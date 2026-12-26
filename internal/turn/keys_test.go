package turn

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type places struct {
	mu   sync.Mutex
	held map[string]string
	n    int
	err  error
}

func (p *places) HoldPlace(_ context.Context, name, who, _ string) (bool, string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return false, "", p.err
	}
	p.n++
	if h := p.held[name]; h != "" && h != who {
		return false, "other", nil
	}
	p.held[name] = who
	return true, "", nil
}

func (p *places) ReleasePlace(_ context.Context, name, who string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.held[name] == who {
		delete(p.held, name)
	}
	return nil
}

func TestKeys(t *testing.T) {
	p := &places{held: map[string]string{}}
	one, two := &Keys{Places: p, Beat: 5 * time.Millisecond, Logf: t.Logf}, &Keys{Places: p, Beat: time.Hour, Logf: t.Logf}
	ctx := t.Context()
	release, err := one.Take(ctx, "b", "a", "b", "")
	if err != nil {
		t.Fatal(err)
	}
	for name, k := range map[string]*Keys{"same process": one, "another": two} {
		// "0" is free, but comes with "b": neither is kept.
		if _, err := k.Take(ctx, "0", "b"); !errors.Is(err, ErrHeld) {
			t.Errorf("%s: %v", name, err)
		}
		other, err := k.Take(ctx, "0")
		if err != nil {
			t.Fatalf("%s: a refusal keeps something: %v", name, err)
		}
		other()
	}
	// How long ten take depends on the clock of the system: 15 ms a tick on
	// Windows.
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		p.mu.Lock()
		n := p.n
		p.mu.Unlock()
		if n >= 10 {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("no sign of life: %d", n)
		}
	}
	release()
	release()
	if len(p.held) != 0 {
		t.Errorf("not released: %v", p.held)
	}
	again, err := two.Take(ctx, "a", "b")
	if err != nil {
		t.Fatal(err)
	}
	again()

	p.err = errors.New("down")
	if _, err := one.Take(ctx, "a"); err == nil {
		t.Error("reserved without the store")
	}
	p.err = nil
	if again, err = one.Take(ctx, "a"); err != nil {
		t.Fatalf("still reserved after a failure: %v", err)
	}
	again()
	alone := &Keys{}
	if release, err = alone.Take(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := alone.Take(ctx, "a"); !errors.Is(err, ErrHeld) {
		t.Errorf("without a store: %v", err)
	}
	release()
}
