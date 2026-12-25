package metrics_test

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

type meter func() ([]core.Usage, error)

func (m meter) Usage(context.Context) ([]core.Usage, error) { return m() }

func ptr[T any](v T) *T { return &v }

func TestRecord(t *testing.T) {
	ctx, st := context.Background(), memory.New()
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	vm := core.SourceRef{System: "proxmox", Instance: "pve", ID: "100"}
	var in, out int64 = 1000, 5000
	var fail error
	var logs []string
	r := &metrics.Recorder{Store: st, Now: func() time.Time { return now }, Logf: func(f string, _ ...any) { logs = append(logs, f) },
		Meters: func() map[string]core.Meter {
			return map[string]core.Meter{
				"pve": meter(func() ([]core.Usage, error) {
					return []core.Usage{
						{Ref: vm, Kind: core.UsageVM, CPU: ptr(1.7), MemUsed: 1, MemTotal: 4, NetInTotal: ptr(in), NetOutTotal: ptr(out)},
						{Ref: core.SourceRef{ID: "silent"}, Kind: core.UsageVM},
					}, nil
				}),
				"down":   meter(func() ([]core.Usage, error) { return nil, fail }),
				"broken": meter(func() ([]core.Usage, error) { panic("bug") }),
			}
		}}
	last := func() metrics.Sample {
		t.Helper()
		if err := r.Record(ctx); err != nil {
			t.Fatal(err)
		}
		list, err := st.UsageNow(ctx, now)
		if err != nil || len(list) != 1 {
			t.Fatalf("%+v, %v", list, err)
		}
		return list[0]
	}
	fail = errors.New("timeout")
	x := last()
	if *x.CPU != 100 || *x.Memory != 25 || x.Disk != nil || x.NetIn != nil {
		t.Errorf("first: %+v", x)
	}
	now, in, out = now.Add(metrics.Every), in+300*50, out+300*10
	if x = last(); x.NetIn == nil || *x.NetIn != 50 || *x.NetOut != 10 {
		t.Errorf("rate: %+v", x)
	}
	now, in = now.Add(metrics.Every), 10 // restarted
	if x = last(); x.NetIn != nil || x.NetOut == nil {
		t.Errorf("after a restart: %+v", x)
	}
	now, in = now.Add(time.Hour), 1e9 // Cairn could not measure for an hour
	if x = last(); x.NetIn != nil {
		t.Errorf("after a gap: %+v", x)
	}
	if n := len(logs); n != 2 { // one per failing source, not one per try
		t.Errorf("logs: %q", logs)
	}
	fail = nil
	last()
	if n := len(logs); n != 3 || !strings.Contains(logs[2], "de nouveau") {
		t.Errorf("logs: %q", logs)
	}
}

func TestReduce(t *testing.T) {
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	at := func(min int, v float64) metrics.Point {
		return metrics.Point{At: start.Add(time.Duration(min) * time.Minute), CPU: &metrics.Value{Avg: v, Max: v + 1}}
	}
	pts := []metrics.Point{at(-5, 99), at(0, 10), at(5, 20), {At: start.Add(8 * time.Minute)}, at(30, 40)}
	got := metrics.Reduce(pts, start, 10*time.Minute)
	if len(got) != 2 || !got[0].At.Equal(start) || math.Abs(got[0].CPU.Avg-15) > 1e-9 || got[0].CPU.Max != 21 || got[0].Memory != nil ||
		!got[1].At.Equal(start.Add(30*time.Minute)) || got[1].CPU.Avg != 40 {
		t.Errorf("%+v", got)
	}
	if pts[1].CPU.Avg != 10 {
		t.Error("the source was changed")
	}
}
