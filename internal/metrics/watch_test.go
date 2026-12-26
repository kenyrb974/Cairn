package metrics_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

func whats(t *testing.T, w *metrics.Watcher) (string, []metrics.Warning) {
	t.Helper()
	list, _, err := w.Look(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, x := range list {
		out = append(out, x.Key())
	}
	return strings.Join(out, " "), list
}

func TestWatchLoad(t *testing.T) {
	st := memory.New()
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	w := &metrics.Watcher{Store: st, Now: func() time.Time { return now }}
	step := func(n int, node, vm metrics.Sample) {
		t.Helper()
		node.Ref, node.Kind = core.SourceRef{ID: "n"}, core.UsageNode
		vm.Ref, vm.Kind = core.SourceRef{ID: "v"}, core.UsageVM
		for range n {
			now = now.Add(metrics.Every)
			node.At, vm.At = now, now
			if err := st.SaveUsage(context.Background(), []metrics.Sample{node, vm}); err != nil {
				t.Fatal(err)
			}
		}
	}
	high := metrics.Sample{CPU: ptr(97.0), Memory: ptr(95.0)}
	n, v := core.SourceRef{ID: "n"}.String(), core.SourceRef{ID: "v"}.String()

	step(5, high, high)
	if got, _ := whats(t, w); got != "" {
		t.Errorf("after 25 minutes: %q", got)
	}
	step(9, high, high)
	all := "cpu:" + n + " memory:" + n + " cpu:" + v // never the memory of a VM
	if got, _ := whats(t, w); got != all {
		t.Errorf("busy: %q", got)
	}
	step(14, metrics.Sample{CPU: ptr(87.0), Memory: ptr(20.0)}, metrics.Sample{CPU: ptr(20.0)})
	if got, _ := whats(t, w); got != "cpu:"+n {
		t.Errorf("hovering: %q", got)
	}
	step(14, metrics.Sample{CPU: ptr(80.0)}, metrics.Sample{CPU: ptr(87.0)})
	if got, _ := whats(t, w); got != "" {
		t.Errorf("back to normal: %q", got)
	}
	step(14, high, high)
	now = now.Add(time.Hour)
	list, measured, err := w.Look(context.Background())
	if err != nil || len(list) != 0 || measured[n] {
		t.Errorf("silent: %v %v", list, err)
	}
}

func TestWatchDisk(t *testing.T) {
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		days int
		disk func(ago float64) float64
		want string
		full float64 // days left
	}{
		"steady":     {14, func(float64) float64 { return 80 }, "", 0},
		"growing":    {14, func(ago float64) float64 { return 80 - ago }, "disk_full", 20},
		"slow":       {14, func(ago float64) float64 { return 80 - ago/10 }, "", 0},
		"too short":  {3, func(ago float64) float64 { return 80 - 3*ago }, "", 0},
		"new disk":   {14, func(ago float64) float64 { return 50 - 3*ago }, "", 0},
		"shrinking":  {14, func(ago float64) float64 { return 70 + ago }, "", 0},
		"one copy":   {14, func(ago float64) float64 { return map[bool]float64{true: 75, false: 60}[ago < 2] }, "", 0},
		"full":       {14, func(float64) float64 { return 95 }, "disk", 0},
		"both":       {14, func(ago float64) float64 { return 100 - ago }, "disk disk_full", 0},
		"cleaned up": {14, func(ago float64) float64 { return map[bool]float64{true: 80, false: 100}[ago < 1.5] - 1.5*ago }, "disk_full", 13},
	} {
		st := memory.New()
		var list []metrics.Sample
		ref := core.SourceRef{ID: "s"}
		for h := c.days * 24; h >= 0; h-- {
			v := max(c.disk(float64(h)/24), 0)
			list = append(list, metrics.Sample{Ref: ref, Kind: core.UsageStorage, At: now.Add(-time.Duration(h) * time.Hour), Disk: &v})
		}
		if err := st.SaveUsage(context.Background(), list); err != nil {
			t.Fatal(err)
		}
		got, warnings := whats(t, &metrics.Watcher{Store: st, Now: func() time.Time { return now }})
		if got = strings.ReplaceAll(got, ":"+ref.String(), ""); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
			continue
		}
		if c.full > 0 {
			if left := warnings[0].FullAt.Sub(now).Hours() / 24; left < c.full-2 || left > c.full+2 {
				t.Errorf("%s: full in %.1f days, want %v", name, left, c.full)
			}
		}
	}
}

// New limits count at once, even on what was looked at a moment ago.
func TestWatchLimits(t *testing.T) {
	st := memory.New()
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC)
	var list []metrics.Sample
	for h := 14 * 24; h >= 0; h-- {
		v := 82 - float64(h)/24
		list = append(list, metrics.Sample{Ref: core.SourceRef{ID: "s"}, Kind: core.UsageStorage, At: now.Add(-time.Duration(h) * time.Hour), Disk: &v})
	}
	if err := st.SaveUsage(t.Context(), list); err != nil {
		t.Fatal(err)
	}
	limits := metrics.DefaultLimits
	w := &metrics.Watcher{Store: st, Now: func() time.Time { return now }, Limits: func() metrics.Limits { return limits }}
	for _, c := range []struct {
		limits metrics.Limits
		want   string
	}{
		{metrics.DefaultLimits, "disk_full"}, // full in 18 days
		{metrics.Limits{Disk: 80}, "disk"},
		{metrics.Limits{Disk: 85, FullDays: 30}, "disk disk_full"}, // still given until 80
		{metrics.Limits{Disk: 95, FullDays: 13}, "disk_full"},      // still given until 19 days
		{metrics.Limits{}, ""},
		{metrics.Limits{Disk: 85, FullDays: 13}, ""},
	} {
		limits = c.limits
		found, err := w.Warnings(t.Context())
		var got []string
		for _, x := range found {
			got = append(got, x.What)
		}
		if err != nil || strings.Join(got, " ") != c.want {
			t.Errorf("%+v: %v %v, want %q", c.limits, got, err, c.want)
		}
	}
}
