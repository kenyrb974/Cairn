package core

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type funcCollector struct {
	name string
	run  func(ctx context.Context) (*Partial, error)
}

func (f funcCollector) Name() string                                  { return f.name }
func (f funcCollector) System() string                                { return "fake" }
func (f funcCollector) Kind() Kind                                    { return KindPanel }
func (f funcCollector) Collect(ctx context.Context) (*Partial, error) { return f.run(ctx) }

func good(ctx context.Context) (*Partial, error) {
	return &Partial{Servers: []Server{{Name: "ok"}}}, nil
}

// An adapter that panics is a failed source, not the end of the process.
func TestCollectSurvivesAPanickingAdapter(t *testing.T) {
	inv := Collect(context.Background(), []Collector{
		funcCollector{"good", good},
		funcCollector{"broken", func(context.Context) (*Partial, error) { var m map[string]int; m["x"] = 1; return nil, nil }},
	}, nil, time.Now)
	if len(inv.Servers) != 1 {
		t.Fatalf("the healthy source was lost: %+v", inv)
	}
	if len(inv.Errors) != 1 || inv.Errors[0].Source != "broken" || !strings.Contains(inv.Errors[0].Err, "internal error") {
		t.Fatalf("errors = %+v", inv.Errors)
	}
}

// A source that ignores its context, or is just slow, must leave time to
// save what the others returned.
func TestCollectLeavesTimeToSave(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	inv := Collect(ctx, []Collector{
		funcCollector{"good", good},
		funcCollector{"slow", func(ctx context.Context) (*Partial, error) { <-ctx.Done(); return nil, ctx.Err() }},
	}, nil, time.Now)
	if ctx.Err() != nil {
		t.Fatal("no time left to save the inventory")
	}
	if len(inv.Servers) != 1 || len(inv.Errors) != 1 {
		t.Fatalf("inventory = %+v", inv)
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatal("deadline spent")
	}
}
