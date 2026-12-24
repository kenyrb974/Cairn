package tasks

import (
	"fmt"
	"strings"
	"time"
)

// Schedule gives the next run strictly after a given time.
type Schedule interface {
	Next(after time.Time) time.Time
	String() string
}

type every struct{ d time.Duration }

func (e every) Next(after time.Time) time.Time { return after.Add(e.d) }
func (e every) String() string                 { return "every " + e.d.String() }

// clock runs at a wall-clock time, every day or on one weekday.
type clock struct {
	hour, min int
	weekday   time.Weekday
	weekly    bool
	loc       *time.Location
}

func (c clock) Next(after time.Time) time.Time {
	t := after.In(c.loc)
	cand := time.Date(t.Year(), t.Month(), t.Day(), c.hour, c.min, 0, 0, c.loc)
	for i := 0; i < 8; i++ {
		if cand.After(after) && (!c.weekly || cand.Weekday() == c.weekday) {
			return cand
		}
		// time.Date keeps the wall-clock time across daylight saving changes.
		cand = time.Date(cand.Year(), cand.Month(), cand.Day()+1, c.hour, c.min, 0, 0, c.loc)
	}
	return cand
}

func (c clock) String() string {
	if c.weekly {
		return fmt.Sprintf("weekly %s %02d:%02d", weekdayNames[c.weekday], c.hour, c.min)
	}
	return fmt.Sprintf("daily %02d:%02d", c.hour, c.min)
}

var weekdayNames = map[time.Weekday]string{
	time.Monday: "mon", time.Tuesday: "tue", time.Wednesday: "wed", time.Thursday: "thu",
	time.Friday: "fri", time.Saturday: "sat", time.Sunday: "sun",
}

// MinEvery is the shortest interval: the sources have rate limits.
const MinEvery = time.Minute

// ParseSchedule reads "every 15m", "daily 06:00" or "weekly mon 07:30".
// Wall-clock times are in loc.
func ParseSchedule(spec string, loc *time.Location) (Schedule, error) {
	f := strings.Fields(strings.ToLower(spec))
	bad := fmt.Errorf("schedule %q: want \"every 15m\", \"daily 06:00\" or \"weekly mon 07:30\"", spec)
	if len(f) == 0 {
		return nil, bad
	}
	switch f[0] {
	case "every":
		if len(f) != 2 {
			return nil, bad
		}
		d, err := time.ParseDuration(f[1])
		if err != nil {
			return nil, bad
		}
		if d < MinEvery {
			return nil, fmt.Errorf("schedule %q: at least %s between runs", spec, MinEvery)
		}
		return every{d}, nil
	case "daily":
		if len(f) != 2 {
			return nil, bad
		}
		h, m, err := hhmm(f[1])
		if err != nil {
			return nil, fmt.Errorf("schedule %q: %w", spec, err)
		}
		return clock{hour: h, min: m, loc: loc}, nil
	case "weekly":
		if len(f) != 3 {
			return nil, bad
		}
		var wd time.Weekday = -1
		for d, n := range weekdayNames {
			if n == f[1] {
				wd = d
			}
		}
		if wd < 0 {
			return nil, fmt.Errorf("schedule %q: day must be mon, tue, wed, thu, fri, sat or sun", spec)
		}
		h, m, err := hhmm(f[2])
		if err != nil {
			return nil, fmt.Errorf("schedule %q: %w", spec, err)
		}
		return clock{hour: h, min: m, weekday: wd, weekly: true, loc: loc}, nil
	}
	return nil, bad
}

func hhmm(s string) (int, int, error) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, 0, fmt.Errorf("time %q: want HH:MM", s)
	}
	return t.Hour(), t.Minute(), nil
}

// Interval is the time between two runs of an "every" schedule, 0 for the
// others.
func Interval(spec string) time.Duration {
	s, err := ParseSchedule(spec, time.UTC)
	if e, ok := s.(every); err == nil && ok {
		return e.d
	}
	return 0
}
