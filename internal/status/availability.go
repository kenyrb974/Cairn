package status

import (
	"slices"
	"strconv"
	"time"
)

// Window is a stretch of time that ends now, on the availability table.
type Window struct {
	Key    string
	Months int
	Days   int
	Hours  int
}

// Windows are those of the table. The longest fits in what the store keeps.
var Windows = []Window{{Key: "24h", Hours: 24}, {Key: "7d", Days: 7}, {Key: "30d", Days: 30}, {Key: "90d", Days: 90}, {Key: "12m", Months: 12}}

// Start is when the window opens.
func (w Window) Start(now time.Time) time.Time {
	return now.AddDate(0, -w.Months, -w.Days).Add(-time.Duration(w.Hours) * time.Hour)
}

// Span is what was measured over a window, all components together.
type Span struct {
	Window   Window
	Measured int           // components with at least one measure
	Uptime   int           // thousandths of a percent, rounded down
	Up, Down time.Duration // on average, for each of them
	// Outages are the moments when at least one component was down: two that
	// fall together make one.
	Outages int
	Mean    time.Duration // length of an outage
	// Since is the first measure, when it came after the window opened.
	Since *time.Time
	Took  time.Duration // average response time; 0: not measured
}

// Availability sums up the components over each window. Time that nobody
// measured counts neither as available nor as an outage, and neither does a
// maintenance: Days follows the same rule.
func Availability(components []string, periods []Period, times []Times, now time.Time) []Span {
	out := make([]Span, len(Windows))
	for i, w := range Windows {
		start := w.Start(now)
		s := Span{Window: w}
		var up, all time.Duration
		var first time.Time
		var down []Period
		for _, id := range components {
			var measured time.Duration
			for _, p := range periods {
				if p.Component != id || p.State == Unknown || p.State == Maintenance {
					continue
				}
				if p.From.Before(start) {
					p.From = start
				}
				if p.To.After(now) {
					p.To = now
				}
				span := p.To.Sub(p.From)
				if span <= 0 {
					continue
				}
				if first.IsZero() || p.From.Before(first) {
					first = p.From
				}
				measured += span
				if p.State == Down {
					down = append(down, p)
				} else {
					up += span
				}
			}
			if measured > 0 {
				s.Measured++
				all += measured
			}
		}
		s.Took = average(times, components, start)
		if s.Measured > 0 {
			// In milliseconds: a year of nanoseconds times 100000 overflows.
			s.Uptime = int(up.Milliseconds() * 100_000 / max(1, all.Milliseconds()))
			n := time.Duration(s.Measured)
			s.Up, s.Down = up/n, (all-up)/n
			if first.Sub(start) > MaxGap {
				s.Since = &first
			}
			var total time.Duration
			s.Outages, total = together(down)
			if s.Outages > 0 {
				s.Mean = total / time.Duration(s.Outages)
			}
		}
		out[i] = s
	}
	return out
}

// Outages lists what was measured since a time, newest first, declared or
// not. Undeclared leaves out those an incident tells about.
func Outages(components []string, periods []Period, since, now time.Time) []Outage {
	var down []Period
	for _, p := range periods {
		if p.State != Down || !p.To.After(since) || !slices.Contains(components, p.Component) {
			continue
		}
		// The last period of a component grows at each measure.
		if p.To.After(p.From) || now.Sub(p.To) <= MaxGap {
			down = append(down, p)
		}
	}
	out := merge(down)
	slices.Reverse(out)
	// What is down now has no later period of another state.
	for i := range out {
		if now.Sub(out[i].To) > MaxGap {
			continue
		}
		for _, id := range out[i].Components {
			var last Period
			for _, p := range periods {
				if p.Component == id && !p.From.Before(last.From) {
					last = p
				}
			}
			out[i].Ongoing = out[i].Ongoing || last.State == Down
		}
	}
	return out
}

// merge makes one outage of those that overlap, or follow each other within
// MaxGap. Oldest first.
func merge(down []Period) []Outage {
	slices.SortFunc(down, func(a, b Period) int { return a.From.Compare(b.From) })
	var out []Outage
	for _, p := range down {
		if n := len(out); n > 0 && p.From.Sub(out[n-1].To) <= MaxGap {
			o := &out[n-1]
			if p.To.After(o.To) {
				o.To = p.To
			}
			if !slices.Contains(o.Components, p.Component) {
				o.Components = append(o.Components, p.Component)
			}
			continue
		}
		out = append(out, Outage{From: p.From, To: p.To, Components: []string{p.Component}})
	}
	return out
}

// together counts the outages, and how long they lasted in all.
func together(down []Period) (n int, total time.Duration) {
	list := merge(down)
	for _, o := range list {
		total += o.To.Sub(o.From)
	}
	return len(list), total
}

// Times are the response times of one component on one UTC day.
type Times struct {
	Component string    `bson:"component"`
	Day       time.Time `bson:"day"`
	// Hours is by hour of the day, "0" to "23".
	Hours map[string]Took `bson:"h"`
}

// Took adds up answers.
type Took struct {
	Count  int64 `bson:"n"`
	Micros int64 `bson:"us"`
}

// HourOf says where an answer goes in Times.
func HourOf(at time.Time) (day time.Time, hour string) {
	at = at.UTC()
	return at.Truncate(24 * time.Hour), strconv.Itoa(at.Hour())
}

// average is by answer. The hour in which the window opens is counted whole.
func average(times []Times, components []string, start time.Time) time.Duration {
	start = start.UTC().Truncate(time.Hour)
	var sum Took
	for _, t := range times {
		if !slices.Contains(components, t.Component) {
			continue
		}
		for h, v := range t.Hours {
			hour, err := strconv.Atoi(h)
			if err != nil || t.Day.Add(time.Duration(hour)*time.Hour).Before(start) {
				continue
			}
			sum.Count += v.Count
			sum.Micros += v.Micros
		}
	}
	if sum.Count == 0 {
		return 0
	}
	return time.Duration(sum.Micros/sum.Count) * time.Microsecond
}
