package metrics

import (
	"context"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// What a warning is about.
const (
	CPUHigh    = "cpu"
	MemoryHigh = "memory"
	DiskHigh   = "disk"
	DiskFull   = "disk_full" // full soon at the present pace
	CPUHot     = "cpu_hot"
	DiskHot    = "disk_hot"
)

const (
	// A temperature is the average of the last hotFor, over at least
	// hotPoints measures: a processor may be hot for a moment.
	hotFor, hotPoints = 3 * Every, 2
	// A warning ends slack points, or degrees, under the limit that started it: a machine
	// that hovers around the limit does not warn again and again.
	slack = 5
	// Under fullFrom percent, the pace of a disk says little: a new disk that
	// is being filled is not a problem.
	fullFrom = 60
	// The pace of a disk comes from its last trendDays days, and needs at
	// least trendMin of them with a measure.
	trendDays, trendMin = 14, 5
)

// Limits say when a machine is to be watched. Zero: never.
type Limits struct {
	CPU      int `json:"cpu"`       // percent
	Memory   int `json:"memory"`    // percent
	Disk     int `json:"disk"`      // percent
	FullDays int `json:"full_days"` // the disk is full within so many days
	CPUTemp  int `json:"cpu_temp"`  // °C
	DiskTemp int `json:"disk_temp"` // °C
}

// Bounds of the limits other than zero.
const (
	MinLimit, MaxLimit       = 50, 100
	MinFullDays, MaxFullDays = 1, 180
	MinTemp, MaxTemp         = 30, 110
)

var DefaultLimits = Limits{CPU: 90, Memory: 90, Disk: 90, FullDays: 30, CPUTemp: 90, DiskTemp: 70}

func (l Limits) Valid() bool {
	in := func(v, low, high int) bool { return v == 0 || v >= low && v <= high }
	return in(l.CPU, MinLimit, MaxLimit) && in(l.Memory, MinLimit, MaxLimit) && in(l.Disk, MinLimit, MaxLimit) &&
		in(l.FullDays, MinFullDays, MaxFullDays) && in(l.CPUTemp, MinTemp, MaxTemp) && in(l.DiskTemp, MinTemp, MaxTemp)
}

// Of gives the limit behind a kind of warning.
func (l Limits) Of(what string) int {
	switch what {
	case CPUHigh:
		return l.CPU
	case MemoryHigh:
		return l.Memory
	case DiskHigh:
		return l.Disk
	case DiskFull:
		return l.FullDays
	case CPUHot:
		return l.CPUTemp
	case DiskHot:
		return l.DiskTemp
	}
	return 0
}

// start is where a warning starts, or ends once it is given.
func (l Limits) start(what string, given bool) float64 {
	v := l.Of(what)
	switch {
	case v == 0:
		return math.Inf(1)
	case given:
		return float64(v - slack)
	}
	return float64(v)
}

// within is how far a full disk is announced: half as long again once it is.
func (l Limits) within(given bool) time.Duration {
	d := time.Duration(l.FullDays) * 24 * time.Hour
	if given {
		d += d / 2
	}
	return d
}

// Warning is a machine that is short of something, or soon will be.
type Warning struct {
	Ref  core.SourceRef `json:"-"`
	Kind string         `json:"-"`
	Name string         `json:"-"`
	Host string         `json:"-"`
	What string         `json:"what"`
	// Value is a percentage: the average of the last hour for the processor
	// and the memory, the last measure for a disk.
	Value  float64   `json:"value_pct,omitzero"`
	FullAt time.Time `json:"full_at,omitzero"` // DiskFull only
	// Celsius is the average of the last measures, for CPUHot and DiskHot.
	Celsius float64 `json:"value_celsius,omitzero"`
}

// Key tells the warnings of a machine apart.
func (w Warning) Key() string { return w.What + ":" + w.Ref.String() }

// Watcher looks for machines to watch in the measures. It remembers what it
// found, to end a warning only when things are clearly better.
type Watcher struct {
	Store Store
	Now   func() time.Time
	// Limits gives the current limits. Nil: DefaultLimits.
	Limits func() Limits

	mu       sync.Mutex
	at       time.Time
	used     Limits // those of the last look
	found    []Warning
	measured map[string]bool // references measured the last time, and "cpu_hot:" or "disk_hot:" before those whose temperature is
	trendAt  time.Time
	fullAt   map[string]time.Time
}

// Warnings gives what was found a moment ago, or looks again.
func (w *Watcher) Warnings(ctx context.Context) ([]Warning, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if d := w.Now().Sub(w.at); d < 0 || d >= Every || w.used != w.limits() {
		if err := w.look(ctx); err != nil {
			return nil, err
		}
	}
	return slices.Clone(w.found), nil
}

// Look looks now. measured holds the references of the machines that still
// answer, and the Key of a temperature warning when that temperature is known: one that went silent is neither short of anything nor back to normal.
func (w *Watcher) Look(ctx context.Context) (found []Warning, measured map[string]bool, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.look(ctx); err != nil {
		return nil, nil, err
	}
	return slices.Clone(w.found), w.measured, nil
}

func (w *Watcher) limits() Limits {
	if w.Limits == nil {
		return DefaultLimits
	}
	return w.Limits()
}

func (w *Watcher) look(ctx context.Context) error {
	now, limits := w.Now(), w.limits()
	list, err := w.Store.UsageNow(ctx, now.Add(-maxGap))
	if err != nil {
		return err
	}
	trends := w.fullAt
	fresh := now.Sub(w.trendAt) >= time.Hour || now.Before(w.trendAt)
	if fresh {
		trends = map[string]time.Time{}
	}
	before := map[string]bool{}
	for _, x := range w.found {
		before[x.Key()] = true
	}
	var found []Warning
	measured := map[string]bool{}
	for _, x := range list {
		ref := x.Ref.String()
		measured[ref] = true
		warn := Warning{Ref: x.Ref, Kind: x.Kind, Name: x.Name, Host: x.Host}
		limit := func(what string) float64 { return limits.start(what, before[what+":"+ref]) }

		memory := x.Memory
		if x.Kind == core.UsageVM || x.Kind == core.UsageServer {
			// A hypervisor counts the cache of the guest as used, and a Java
			// server takes all it is given from the start.
			memory = nil
		}
		if over(x.CPU, limits.start(CPUHigh, true)) || over(memory, limits.start(MemoryHigh, true)) || before[CPUHigh+":"+ref] || before[MemoryHigh+":"+ref] {
			cpu, mem, err := w.lastHour(ctx, ref, now)
			if err != nil {
				return err
			}
			if over(cpu, limit(CPUHigh)) {
				warn.What, warn.Value = CPUHigh, *cpu
				found = append(found, warn)
			}
			if memory != nil && over(mem, limit(MemoryHigh)) {
				warn.What, warn.Value = MemoryHigh, *mem
				found = append(found, warn)
			}
		}

		if x.CPUTemp != nil || x.DiskTemp != nil {
			points, err := w.Store.UsageHistory(ctx, ref, now.Add(-hotFor), false)
			if err != nil {
				return err
			}
			var last Point // over the whole time
			if len(points) >= hotPoints {
				last = Reduce(points, points[0].At, 2*hotFor)[0]
			}
			for _, t := range []struct {
				what string
				now  *float64
				last *Value
			}{{CPUHot, x.CPUTemp, last.CPUTemp}, {DiskHot, x.DiskTemp, last.DiskTemp}} {
				key := t.what + ":" + ref
				if t.now == nil || t.last == nil {
					continue
				}
				measured[key] = true
				if hot := warn; over(&t.last.Avg, limits.start(t.what, before[key])) {
					hot.What, hot.Celsius = t.what, t.last.Avg
					found = append(found, hot)
				}
			}
		}

		if x.Disk == nil {
			continue
		}
		if over(x.Disk, limit(DiskHigh)) {
			warn.What, warn.Value = DiskHigh, *x.Disk
			found = append(found, warn)
		}
		if fresh && *x.Disk >= fullFrom {
			points, err := w.Store.UsageHistory(ctx, ref, now.AddDate(0, 0, -trendDays), true)
			if err != nil {
				return err
			}
			if at, ok := fullAt(points, *x.Disk, now); ok {
				trends[ref] = at
			}
		}
		if at, ok := trends[ref]; ok && *x.Disk >= fullFrom && limits.FullDays > 0 && at.Sub(now) <= limits.within(before[DiskFull+":"+ref]) {
			warn.What, warn.Value, warn.FullAt = DiskFull, *x.Disk, at
			found = append(found, warn)
		}
	}
	slices.SortStableFunc(found, func(a, b Warning) int { return strings.Compare(a.Name, b.Name) })
	if fresh {
		w.trendAt, w.fullAt = now, trends
	}
	w.at, w.used, w.found, w.measured = now, limits, found, measured
	return nil
}

func over(v *float64, limit float64) bool { return v != nil && *v >= limit }

// lastHour averages the processor and the memory; nil when the hour is not
// covered.
func (w *Watcher) lastHour(ctx context.Context, ref string, now time.Time) (cpu, memory *float64, err error) {
	points, err := w.Store.UsageHistory(ctx, ref, now.Add(-time.Hour), false)
	if err != nil || len(points) < int(time.Hour/Every)/2 || now.Sub(points[0].At) < 45*time.Minute {
		return nil, nil, err
	}
	all := Reduce(points, points[0].At, 2*time.Hour)[0]
	if all.CPU != nil {
		cpu = &all.CPU.Avg
	}
	if all.Memory != nil {
		memory = &all.Memory.Avg
	}
	return cpu, memory, nil
}

// fullAt says when a disk will be full at the pace of its daily averages.
// The pace is the median of the slopes between every two days, which one
// clean-up or one large copy does not change.
func fullAt(points []Point, last float64, now time.Time) (time.Time, bool) {
	type day struct{ x, y float64 }
	var days []day
	for _, p := range Reduce(points, now.AddDate(0, 0, -trendDays), 24*time.Hour) {
		if p.Disk != nil {
			days = append(days, day{float64(p.At.Unix()) / 86400, p.Disk.Avg})
		}
	}
	if len(days) < trendMin {
		return time.Time{}, false
	}
	var slopes []float64
	for i, a := range days {
		for _, b := range days[i+1:] {
			slopes = append(slopes, (b.y-a.y)/(b.x-a.x))
		}
	}
	slices.Sort(slopes)
	n := len(slopes)
	pace := (slopes[(n-1)/2] + slopes[n/2]) / 2
	left := math.Max(100-last, 0)
	if pace <= 0 || left/pace > 365 {
		return time.Time{}, false
	}
	return now.Add(time.Duration(left / pace * float64(24*time.Hour))), true
}
