package metrics

import (
	"cmp"
	"context"
	"maps"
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
	CPUFull    = "cpu_full"  // at its limit soon, likewise
	MemoryFull = "memory_full"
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
	// That of a processor or of a memory goes up and down with the week, so
	// it comes from four whole weeks and needs two. Under loadFrom percent
	// over the last week, it is too far from its limit to say anything.
	loadDays, loadMin, loadFrom = 28, 14, 40
)

// Limits say when a machine is to be watched. Zero: never.
type Limits struct {
	CPU      int `json:"cpu"`       // percent
	Memory   int `json:"memory"`    // percent
	Disk     int `json:"disk"`      // percent
	FullDays int `json:"full_days"` // the disk is full within so many days
	CPUTemp  int `json:"cpu_temp"`  // °C
	DiskTemp int `json:"disk_temp"` // °C
	LoadDays int `json:"load_days"` // the processor or the memory reaches its limit within so many days
}

// LimitSet is the limits of all the machines, and those of the machines
// that have their own, by reference.
type LimitSet struct {
	All Limits
	Own map[string]Limits
}

// For gives the limits of a machine.
func (s LimitSet) For(ref string) Limits {
	if l, ok := s.Own[ref]; ok {
		return l
	}
	return s.All
}

func (s LimitSet) equal(o LimitSet) bool { return s.All == o.All && maps.Equal(s.Own, o.Own) }

// Bounds of the limits other than zero.
const (
	MinLimit, MaxLimit       = 50, 100
	MinFullDays, MaxFullDays = 1, 180
	MinTemp, MaxTemp         = 30, 110
)

var DefaultLimits = Limits{CPU: 90, Memory: 90, Disk: 90, FullDays: 30, CPUTemp: 90, DiskTemp: 70, LoadDays: 30}

func (l Limits) Valid() bool {
	in := func(v, low, high int) bool { return v == 0 || v >= low && v <= high }
	return in(l.CPU, MinLimit, MaxLimit) && in(l.Memory, MinLimit, MaxLimit) && in(l.Disk, MinLimit, MaxLimit) &&
		in(l.FullDays, MinFullDays, MaxFullDays) && in(l.CPUTemp, MinTemp, MaxTemp) && in(l.DiskTemp, MinTemp, MaxTemp) &&
		in(l.LoadDays, MinFullDays, MaxFullDays)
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
	case CPUFull, MemoryFull:
		return l.LoadDays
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

// within is how far DiskFull, CPUFull or MemoryFull is announced: half as
// long again once it is.
func (l Limits) within(what string, given bool) time.Duration {
	d := time.Duration(l.Of(what)) * 24 * time.Hour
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
	FullAt time.Time `json:"full_at,omitzero"` // DiskFull, CPUFull and MemoryFull
	// Limit is the percentage reached at FullAt.
	Limit int `json:"limit_pct,omitzero"`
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
	Limits func() LimitSet

	mu       sync.Mutex
	at       time.Time
	used     LimitSet // those of the last look
	found    []Warning
	measured map[string]bool // references measured the last time, and "cpu_hot:" or "disk_hot:" before those whose temperature is
	trendAt  time.Time
	forecast map[string]Forecast // by Key
}

// Forecast is when something reaches its limit at the present pace, within a
// year.
type Forecast struct {
	What  string // DiskFull, CPUFull or MemoryFull
	At    time.Time
	Limit int     // percent
	Now   float64 // percent: the last measure of a disk, the average of a week otherwise
}

// Forecasts gives what is known of a machine, soon or not. Call it after
// Warnings.
func (w *Watcher) Forecasts(ref string) []Forecast {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []Forecast
	for _, what := range []string{CPUFull, MemoryFull, DiskFull} {
		if f, ok := w.forecast[what+":"+ref]; ok {
			out = append(out, f)
		}
	}
	return out
}

// Warnings gives what was found a moment ago, or looks again.
func (w *Watcher) Warnings(ctx context.Context) ([]Warning, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if d := w.Now().Sub(w.at); d < 0 || d >= Every || !w.used.equal(w.limits()) {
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

func (w *Watcher) limits() LimitSet {
	if w.Limits == nil {
		return LimitSet{All: DefaultLimits}
	}
	return w.Limits()
}

func (w *Watcher) look(ctx context.Context) error {
	now, set := w.Now(), w.limits()
	list, err := w.Store.UsageNow(ctx, now.Add(-maxGap))
	if err != nil {
		return err
	}
	trends := w.forecast
	// The limits are part of a forecast.
	fresh := now.Sub(w.trendAt) >= time.Hour || now.Before(w.trendAt) || !w.used.equal(set)
	if fresh {
		trends = map[string]Forecast{}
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
		limits := set.For(ref)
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

		if over(x.Disk, limit(DiskHigh)) {
			warn.What, warn.Value = DiskHigh, *x.Disk
			found = append(found, warn)
		}
		if fresh {
			own := x
			own.Memory = memory
			if x.Kind == core.UsageServer { // its load follows the players
				own.CPU = nil
			}
			list, err := w.foresee(ctx, own, limits, now)
			if err != nil {
				return err
			}
			for _, f := range list {
				trends[f.What+":"+ref] = f
			}
		}
		for _, what := range []string{CPUFull, MemoryFull, DiskFull} {
			key := what + ":" + ref
			f, ok := trends[key]
			if !ok || limits.Of(what) == 0 || f.At.Sub(now) > limits.within(what, before[key]) || what == DiskFull && !over(x.Disk, fullFrom) {
				continue
			}
			soon := warn
			soon.What, soon.Value, soon.FullAt, soon.Limit = what, f.Now, f.At, f.Limit
			if what == DiskFull {
				soon.Value = *x.Disk
			}
			found = append(found, soon)
		}
	}
	slices.SortStableFunc(found, func(a, b Warning) int { return strings.Compare(a.Name, b.Name) })
	if fresh {
		w.trendAt, w.forecast = now, trends
	}
	w.at, w.used, w.found, w.measured = now, set, found, measured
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

// foresee looks for what reaches its limit within a year at its present pace.
func (w *Watcher) foresee(ctx context.Context, x Sample, l Limits, now time.Time) ([]Forecast, error) {
	disk := over(x.Disk, fullFrom)
	if !disk && x.CPU == nil && x.Memory == nil {
		return nil, nil
	}
	points, err := w.Store.UsageHistory(ctx, x.Ref.String(), now.AddDate(0, 0, -loadDays), true)
	if err != nil {
		return nil, err
	}
	var out []Forecast
	days := func(n int, of func(Point) *Value) []day {
		var out []day
		for _, p := range Reduce(points, now.AddDate(0, 0, -n), 24*time.Hour) {
			if v := of(p); v != nil {
				out = append(out, day{float64(p.At.Unix()) / 86400, v.Avg})
			}
		}
		return out
	}
	add := func(what string, last, limit, pace float64) {
		if left := math.Max(limit-last, 0); pace > 0 && left/pace <= 365 {
			out = append(out, Forecast{What: what, At: now.Add(time.Duration(left / pace * float64(24*time.Hour))), Limit: int(limit), Now: last})
		}
	}
	for _, v := range []struct {
		what  string
		on    bool
		limit int
		of    func(Point) *Value
	}{{CPUFull, x.CPU != nil, l.CPU, func(p Point) *Value { return p.CPU }}, {MemoryFull, x.Memory != nil, l.Memory, func(p Point) *Value { return p.Memory }}} {
		list := days(loadDays, v.of)
		if !v.on || len(list) < loadMin {
			continue
		}
		week := 0.0
		for _, d := range list[len(list)-7:] {
			week += d.y / 7
		}
		limit := float64(cmp.Or(v.limit, DefaultLimits.Of(CPUHigh)))
		// One already at its limit has its own warning. A load that only
		// sways goes down between as many days as it goes up.
		if low, pace := paces(list); week >= loadFrom && week < limit && low > 0 {
			add(v.what, week, limit, pace)
		}
	}
	if list := days(trendDays, func(p Point) *Value { return p.Disk }); disk && len(list) >= trendMin {
		_, pace := paces(list)
		add(DiskFull, *x.Disk, 100, pace)
	}
	return out, nil
}

// day is a daily average; x counts days.
type day struct{ x, y float64 }

// paces gives the first quarter and the median of the slopes between every
// two days, in points per day. One clean-up or one large copy does not change
// the median.
func paces(days []day) (low, median float64) {
	var slopes []float64
	for i, a := range days {
		for _, b := range days[i+1:] {
			slopes = append(slopes, (b.y-a.y)/(b.x-a.x))
		}
	}
	slices.Sort(slopes)
	n := len(slopes)
	return slopes[n/4], (slopes[(n-1)/2] + slopes[n/2]) / 2
}
