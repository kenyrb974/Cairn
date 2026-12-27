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
	w := &metrics.Watcher{Store: st, Now: func() time.Time { return now }, Limits: func() metrics.LimitSet { return metrics.LimitSet{All: limits} }}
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

func TestWatchHeat(t *testing.T) {
	st := memory.New()
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	w := &metrics.Watcher{Store: st, Now: func() time.Time { return now }}
	n := core.SourceRef{ID: "n"}
	step := func(cpu, disk float64) string {
		t.Helper()
		now = now.Add(metrics.Every)
		if err := st.SaveUsage(context.Background(), []metrics.Sample{{Ref: n, Kind: core.UsageNode, At: now, CPUTemp: &cpu, DiskTemp: &disk}}); err != nil {
			t.Fatal(err)
		}
		got, list := whats(t, w)
		for _, x := range list {
			if x.Value != 0 || x.Celsius == 0 {
				t.Errorf("%+v", x)
			}
		}
		return got
	}
	hot := "cpu_hot:" + n.String()
	for i, x := range []struct {
		cpu, disk float64
		want      string
	}{
		{99, 40, ""}, // one measure says little
		{50, 40, ""}, // it was only a moment
		{50, 40, ""}, {50, 40, ""}, {95, 40, ""}, {95, 40, ""}, {95, 40, ""},
		{95, 40, hot}, {87, 40, hot}, {87, 40, hot}, {87, 40, hot}, {87, 40, hot}, {60, 40, ""},
		{50, 90, ""}, {50, 90, ""}, {50, 90, "disk_hot:" + n.String()},
	} {
		if got := step(x.cpu, x.disk); got != x.want {
			t.Errorf("step %d: %q, want %q", i, got, x.want)
		}
	}
	// The machine is still measured, but nothing says its temperature.
	now = now.Add(metrics.Every)
	if err := st.SaveUsage(context.Background(), []metrics.Sample{{Ref: n, Kind: core.UsageNode, At: now, CPU: ptr(5.0)}}); err != nil {
		t.Fatal(err)
	}
	if _, measured, err := w.Look(context.Background()); err != nil || !measured[n.String()] || measured["disk_hot:"+n.String()] {
		t.Errorf("%v %v", measured, err)
	}
}

type fixedMeter []core.Usage

func (m fixedMeter) Usage(context.Context) ([]core.Usage, error) { return m, nil }

func TestExtraCompletes(t *testing.T) {
	st := memory.New()
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	known, alone := core.SourceRef{ID: "known"}, core.SourceRef{ID: "alone"}
	extra := func(r core.SourceRef) core.Usage {
		return core.Usage{Ref: r, Kind: core.UsageNode, Name: "agent", CPU: ptr(0.9), MemUsed: 9, MemTotal: 10, DiskUsed: 1, DiskTotal: 4, CPUTemp: ptr(61.0), Power: ptr(200.0), Faults: []core.Fault{{Kind: core.FaultFan}}, Checked: true, Extra: true}
	}
	r := metrics.Recorder{Store: st, Now: func() time.Time { return now }, Logf: t.Logf, Meters: func() map[string]core.Meter {
		return map[string]core.Meter{
			"a": fixedMeter{extra(known), extra(alone)}, // read first, still second
			"b": fixedMeter{extra(known)},               // another card on the same machine
			"z": fixedMeter{{Ref: known, Kind: core.UsageNode, Name: "hypervisor", CPU: ptr(0.1), MemUsed: 5, MemTotal: 10}},
		}
	}}
	if err := r.Record(context.Background()); err != nil {
		t.Fatal(err)
	}
	list, _ := st.UsageNow(context.Background(), now.Add(-time.Hour))
	if len(list) != 2 {
		t.Fatalf("%+v", list)
	}
	a, k := list[0], list[1]
	if k.Name != "hypervisor" || *k.CPU != 10 || *k.Memory != 50 || *k.Disk != 25 || k.DiskTotal != 4 || *k.CPUTemp != 61 || *k.Power != 200 || !k.Checked || len(k.Faults) != 1 {
		t.Errorf("known: %+v", k)
	}
	if a.Name != "agent" || *a.CPU != 90 || *a.CPUTemp != 61 {
		t.Errorf("alone: %+v", a)
	}
}

func TestWatchOwnLimits(t *testing.T) {
	st := memory.New()
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	a, b := core.SourceRef{ID: "a"}, core.SourceRef{ID: "b"}
	if err := st.SaveUsage(t.Context(), []metrics.Sample{{Ref: a, Kind: core.UsageStorage, At: now, Disk: ptr(92.0)}, {Ref: b, Kind: core.UsageStorage, At: now, Disk: ptr(92.0)}}); err != nil {
		t.Fatal(err)
	}
	set := metrics.LimitSet{All: metrics.DefaultLimits}
	w := &metrics.Watcher{Store: st, Now: func() time.Time { return now }, Limits: func() metrics.LimitSet { return set }}
	if got, _ := whats(t, w); got != "disk:"+a.String()+" disk:"+b.String() {
		t.Errorf("shared: %q", got)
	}
	set.Own = map[string]metrics.Limits{a.String(): {Disk: 100}}
	if list, err := w.Warnings(t.Context()); err != nil || len(list) != 1 || list[0].Ref != b {
		t.Errorf("own: %v %v", list, err)
	}
}

func TestForecastLoad(t *testing.T) {
	now := time.Date(2026, 3, 29, 12, 0, 0, 0, time.UTC)
	week := func(ago float64) float64 { return map[bool]float64{true: 8, false: 0}[int(ago)%7 < 2] } // busier on some days
	for name, c := range map[string]struct {
		days   int
		kind   string
		load   func(ago float64) float64
		limits metrics.Limits
		want   string
		left   float64
	}{
		"steady":           {28, core.UsageNode, func(float64) float64 { return 60 }, metrics.DefaultLimits, "", 0},
		"sways":            {28, core.UsageNode, func(ago float64) float64 { return 55 + 2*week(ago) }, metrics.DefaultLimits, "", 0},
		"growing":          {28, core.UsageNode, func(ago float64) float64 { return 80 - ago + week(ago) }, metrics.DefaultLimits, "cpu_full memory_full", 11},
		"growing slowly":   {28, core.UsageNode, func(ago float64) float64 { return 70 - ago/4 }, metrics.DefaultLimits, "", 0}, // 80 days
		"looked at sooner": {28, core.UsageNode, func(ago float64) float64 { return 70 - ago/4 }, metrics.Limits{CPU: 90, LoadDays: 90}, "cpu_full memory_full", 83},
		"lower limit":      {28, core.UsageNode, func(ago float64) float64 { return 60 - ago/2 }, metrics.Limits{CPU: 70, Memory: 95, LoadDays: 30}, "cpu_full", 23},
		"too short":        {10, core.UsageNode, func(ago float64) float64 { return 80 - ago }, metrics.DefaultLimits, "", 0},
		"far from full":    {28, core.UsageNode, func(ago float64) float64 { return 35 - ago }, metrics.DefaultLimits, "", 0},
		"not watched":      {28, core.UsageNode, func(ago float64) float64 { return 80 - ago }, metrics.Limits{CPU: 90}, "", 0},
		"virtual machine":  {28, core.UsageVM, func(ago float64) float64 { return 80 - ago }, metrics.DefaultLimits, "cpu_full", 13},
		"customer":         {28, core.UsageServer, func(ago float64) float64 { return 80 - ago }, metrics.DefaultLimits, "", 0},
	} {
		st := memory.New()
		ref := core.SourceRef{ID: "s"}
		var list []metrics.Sample
		for h := c.days * 24; h >= 0; h-- {
			v := max(c.load(float64(h)/24), 0)
			list = append(list, metrics.Sample{Ref: ref, Kind: c.kind, At: now.Add(-time.Duration(h) * time.Hour), CPU: &v, Memory: &v})
		}
		if err := st.SaveUsage(t.Context(), list); err != nil {
			t.Fatal(err)
		}
		w := &metrics.Watcher{Store: st, Now: func() time.Time { return now }, Limits: func() metrics.LimitSet { return metrics.LimitSet{All: c.limits} }}
		got, warnings := whats(t, w)
		if got = strings.ReplaceAll(got, ":"+ref.String(), ""); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
			continue
		}
		if c.left > 0 {
			if left := warnings[0].FullAt.Sub(now).Hours() / 24; left < c.left-3 || left > c.left+3 {
				t.Errorf("%s: %.1f days, want %v", name, left, c.left)
			}
		}
		if name == "growing slowly" && len(w.Forecasts(ref.String())) != 2 {
			t.Errorf("a far limit is not forecast: %v", w.Forecasts(ref.String()))
		}
	}
}
