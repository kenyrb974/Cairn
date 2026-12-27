package httpx

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestKept(t *testing.T) {
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	k := Kept[string]{Now: func() time.Time { return now }}
	there := []string{"a", "b"}
	var reads int
	var down error
	get := func(ctx context.Context) ([]string, bool) {
		t.Helper()
		items, kept, err := k.Get(ctx, func(context.Context) (int, error) { return len(there), down },
			func(context.Context) ([]string, error) { reads++; return there, down })
		if !errors.Is(err, down) {
			t.Fatal(err)
		}
		return items, kept
	}
	routine := Routine(t.Context())
	get(routine)
	if _, kept := get(routine); !kept || reads != 1 {
		t.Errorf("same number: read %d times", reads)
	}
	if _, kept := get(t.Context()); kept || reads != 2 {
		t.Errorf("a person asked: read %d times", reads)
	}
	there = []string{"a", "b", "c"}
	if items, kept := get(routine); kept || len(items) != 3 {
		t.Errorf("a new one: %v", items)
	}
	now = now.Add(KeptFor)
	if _, kept := get(routine); kept {
		t.Error("too old, yet kept")
	}
	down = errors.New("down")
	if items, kept := get(routine); kept || items != nil {
		t.Error("an outage is hidden by the memory")
	}
	down = nil
	k.Forget()
	if _, kept := get(routine); kept {
		t.Error("kept once forgotten")
	}
}
