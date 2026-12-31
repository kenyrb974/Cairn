package metrics

import (
	"cmp"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

const (
	// OftenStops: this many stops that nobody asked for are worth a look.
	OftenStops = 3
	// memoryEdge: memory this full just before a stop may explain it.
	memoryEdge = 95
	togetherIn = 10 * time.Minute
	sameHourIn = 15 // minutes around the usual time
	shortRun   = 15 * time.Minute
)

// StopReport sums up the stops of one machine.
type StopReport struct {
	Ref  core.SourceRef
	Kind string
	Name string
	Host string

	Unexpected int // no order is known
	Wanted     int // asked for or planned
	Unknown    int // its system does not say
	Last       time.Time
	Off        bool // still off after the last one

	// What the unexpected stops have in common.
	MemoryFull int           // how many came with the memory almost full
	Together   int           // how many came with at least two others on the same host
	Short      int           // how many came minutes after the one before
	Hour       time.Duration // the time of day most came at, when Daily
	Daily      bool
}

// Often tells that the machine is worth a look.
func (r StopReport) Often() bool { return r.Unexpected >= OftenStops }

// Recurring sums up a list of stops by machine, those that stop the most on
// their own first.
func Recurring(stops []Stop, loc *time.Location) []StopReport {
	stops = slices.Clone(stops)
	slices.SortStableFunc(stops, func(a, b Stop) int { return a.At().Compare(b.At()) })
	byHost := map[string][]Stop{}
	hostOf := func(s Stop) string { return s.Ref.System + ":" + s.Ref.Instance + ":" + s.Host }
	for _, s := range stops {
		if s.Host != "" && s.Cause != core.StopAsked && s.Cause != core.StopPlanned {
			byHost[hostOf(s)] = append(byHost[hostOf(s)], s)
		}
	}
	reports := map[string]*StopReport{}
	unexpected := map[string][]Stop{}
	for _, s := range stops {
		key := s.Ref.String()
		r := reports[key]
		if r == nil {
			r = &StopReport{Ref: s.Ref}
			reports[key] = r
		}
		r.Kind, r.Name, r.Host, r.Last, r.Off = s.Kind, s.Name, s.Host, s.At(), s.Started.IsZero()
		switch s.Cause {
		case core.StopAsked, core.StopPlanned:
			r.Wanted++
			continue
		case core.StopUnexpected:
		default:
			r.Unknown++
			continue
		}
		r.Unexpected++
		if s.Memory != nil && *s.Memory >= memoryEdge {
			r.MemoryFull++
		}
		if list := unexpected[key]; len(list) > 0 && s.At().Sub(list[len(list)-1].At()) <= shortRun {
			r.Short++
		}
		unexpected[key] = append(unexpected[key], s)
		if s.Host != "" && others(byHost[hostOf(s)], s) >= 2 {
			r.Together++
		}
	}
	out := make([]StopReport, 0, len(reports))
	for key, r := range reports {
		r.Hour, r.Daily = usualHour(unexpected[key], loc)
		out = append(out, *r)
	}
	slices.SortFunc(out, func(a, b StopReport) int {
		return cmp.Or(cmp.Compare(b.Unexpected, a.Unexpected), b.Last.Compare(a.Last), cmp.Compare(a.Ref.String(), b.Ref.String()))
	})
	return out
}

// others counts the other machines of a host that stopped about when s did.
// list is sorted by time.
func others(list []Stop, s Stop) int {
	first, _ := slices.BinarySearchFunc(list, s.At().Add(-togetherIn), func(x Stop, t time.Time) int { return x.At().Compare(t) })
	seen := map[core.SourceRef]bool{}
	for _, x := range list[first:] {
		if x.At().Sub(s.At()) > togetherIn {
			break
		}
		if x.Ref != s.Ref {
			seen[x.Ref] = true
		}
	}
	return len(seen)
}

// usualHour finds a time of day that most stops share, on three days at
// least: a task that Cairn does not know of, perhaps.
func usualHour(list []Stop, loc *time.Location) (time.Duration, bool) {
	const day = 24 * 60
	minute := func(s Stop) int { t := s.At().In(loc); return t.Hour()*60 + t.Minute() }
	for _, s := range list {
		days, near := map[string]bool{}, 0
		for _, x := range list {
			d := (minute(x) - minute(s) + day) % day
			if min(d, day-d) <= sameHourIn {
				near++
				days[x.At().In(loc).Format(time.DateOnly)] = true
			}
		}
		if len(days) >= 3 && near*3 >= len(list)*2 {
			return time.Duration(minute(s)) * time.Minute, true
		}
	}
	return 0, false
}
