// Package metrics keeps the history of what machines consume: processor,
// memory, disk, network and electricity, and their temperature. It asks the systems that already measure it
// (core.Meter): installing the agent of Cairn on a machine is a choice, for
// what no other system says of it.
package metrics

import (
	"context"
	"math"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

const (
	// Every is the time between two measures.
	Every = 5 * time.Minute
	// KeepRecent is how long each measure is kept, KeepHours how long the
	// average and the peak of each hour are.
	KeepRecent = 8 * 24 * time.Hour
	KeepHours  = 400 * 24 * time.Hour
)

// Sample is one measure of one machine. Shares are percentages; nil means
// that the system does not say.
type Sample struct {
	Ref  core.SourceRef `json:"ref" bson:"ref"`
	Kind string         `json:"kind" bson:"kind"` // see core.Usage
	Name string         `json:"name" bson:"name"`
	Host string         `json:"host,omitempty" bson:"host,omitempty"`
	At   time.Time      `json:"at" bson:"at"`

	CPU    *float64 `json:"cpu_pct,omitempty" bson:"cpu,omitempty"`
	Memory *float64 `json:"memory_pct,omitempty" bson:"memory,omitempty"`
	Disk   *float64 `json:"disk_pct,omitempty" bson:"disk,omitempty"`
	NetIn  *float64 `json:"net_in_bytes_per_second,omitempty" bson:"net_in,omitempty"`
	NetOut *float64 `json:"net_out_bytes_per_second,omitempty" bson:"net_out,omitempty"`

	CPUTemp  *float64 `json:"cpu_celsius,omitempty" bson:"cpu_temp,omitempty"`
	DiskTemp *float64 `json:"disk_celsius,omitempty" bson:"disk_temp,omitempty"`

	Power *float64 `json:"power_watts,omitempty" bson:"power,omitempty"`

	// Faults of the hardware; they only mean something when Checked.
	Faults  []core.Fault `json:"faults,omitempty" bson:"faults,omitempty"`
	Checked bool         `json:"hardware_checked,omitempty" bson:"checked,omitempty"`

	Players    *float64 `json:"players,omitempty" bson:"players,omitempty"`
	PlayersMax int      `json:"players_max,omitempty" bson:"players_max,omitempty"` // 0: not said

	// Started is when it was last seen starting, SeenUp when it was last seen
	// on: see stops.go. Zero when its system does not say.
	Started time.Time `json:"started_at,omitzero" bson:"started,omitempty"`
	SeenUp  time.Time `json:"seen_up_at,omitzero" bson:"seen_up,omitempty"`

	MemoryUsed  int64 `json:"memory_used_bytes,omitempty" bson:"memory_used,omitempty"`
	MemoryTotal int64 `json:"memory_total_bytes,omitempty" bson:"memory_total,omitempty"`
	DiskUsed    int64 `json:"disk_used_bytes,omitempty" bson:"disk_used,omitempty"`
	DiskTotal   int64 `json:"disk_total_bytes,omitempty" bson:"disk_total,omitempty"`
}

// Value sums up a stretch of time.
type Value struct {
	Avg float64 `json:"avg"`
	Max float64 `json:"max"`
}

// Point is a machine over a stretch of time that starts at At.
type Point struct {
	At     time.Time `json:"at"`
	CPU    *Value    `json:"cpu_pct,omitempty"`
	Memory *Value    `json:"memory_pct,omitempty"`
	Disk   *Value    `json:"disk_pct,omitempty"`
	NetIn  *Value    `json:"net_in_bytes_per_second,omitempty"`
	NetOut *Value    `json:"net_out_bytes_per_second,omitempty"`

	CPUTemp  *Value `json:"cpu_celsius,omitempty"`
	DiskTemp *Value `json:"disk_celsius,omitempty"`

	Players *Value `json:"players,omitempty"`
	Power   *Value `json:"power_watts,omitempty"`
}

// Fields is how many values a measure may hold.
const Fields = 9

// Values gives the fields in a fixed order, to treat them alike.
func (p *Point) Values() [Fields]**Value {
	return [Fields]**Value{&p.CPU, &p.Memory, &p.Disk, &p.NetIn, &p.NetOut, &p.CPUTemp, &p.DiskTemp, &p.Players, &p.Power}
}

// Values are in the order of Point.Values.
func (s Sample) Values() [Fields]*float64 {
	return [Fields]*float64{s.CPU, s.Memory, s.Disk, s.NetIn, s.NetOut, s.CPUTemp, s.DiskTemp, s.Players, s.Power}
}

// Point is the measure alone.
func (s Sample) Point() Point {
	p := Point{At: s.At}
	for i, dst := range p.Values() {
		if v := s.Values()[i]; v != nil {
			*dst = &Value{*v, *v}
		}
	}
	return p
}

// Store keeps the measures.
type Store interface {
	SaveUsage(ctx context.Context, list []Sample) error
	// UsageNow gives the last measure of each machine seen since a time.
	UsageNow(ctx context.Context, since time.Time) ([]Sample, error)
	// UsageHistory gives the points of a machine since a time, oldest
	// first: one per measure, or one per hour. Empty for an unknown machine.
	UsageHistory(ctx context.Context, ref string, since time.Time, hourly bool) ([]Point, error)
}

// Reduce groups points into slices of the given length counted from
// start, so that a chart has no more points than it can show. A slice
// without a measure gives no point.
func Reduce(points []Point, start time.Time, slice time.Duration) []Point {
	var out []Point
	var n [Fields]int
	last := int64(math.MinInt64)
	for _, p := range points {
		if p.At.Before(start) {
			continue
		}
		k := int64(p.At.Sub(start) / slice)
		if k != last {
			out, n, last = append(out, Point{At: start.Add(time.Duration(k) * slice)}), [Fields]int{}, k
		}
		dst := out[len(out)-1].Values()
		for i, src := range p.Values() {
			if *src == nil {
				continue
			}
			if *dst[i] == nil {
				*dst[i] = &Value{Max: math.Inf(-1)}
			}
			v := *dst[i]
			n[i]++
			v.Avg += ((*src).Avg - v.Avg) / float64(n[i])
			v.Max = max(v.Max, (*src).Max)
		}
	}
	return out
}
