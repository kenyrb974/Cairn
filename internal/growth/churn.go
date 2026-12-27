package growth

import (
	"slices"
	"strings"
	"time"
)

// Stop is a service that was live one month and not the next.
type Stop struct {
	Source, ID string
	Month      time.Time // when it was noticed
	Stayed     int       // days; -1: unknown
}

// Ref is the core.SourceRef of the service, as a string.
func (s Stop) Ref() string { return s.Source + ":" + s.ID }

// Cohort follows the services that began in the same month.
type Cohort struct {
	Month time.Time
	Size  int
	Kept  []int // still live after CohortAges[i] months; -1: too early, or not read
}

// CohortAges are the ages looked at, in months.
var CohortAges = []int{1, 3, 6, 12}

// Pct is the share kept at the i-th age, -1 when unknown.
func (c Cohort) Pct(i int) int {
	if c.Size == 0 || c.Kept[i] < 0 {
		return -1
	}
	return (100*c.Kept[i] + c.Size/2) / c.Size
}

// Churn says which services end, and when.
type Churn struct {
	Stops   []Stop // newest first
	Bands   []Band // stops by age
	Dated   int    // stops whose age is known
	Median  int    // days, of those; -1: unknown
	Cohorts []Cohort
}

// BuildChurn reads the marks of the period (see Build). A service that comes
// back later is counted once per stop.
func BuildChurn(marks []Mark, o Options) Churn {
	out := Churn{Median: -1, Bands: slices.Clone(bands)}
	now := parseMonth(MonthKey(o.Now, o.Loc))
	from := now.AddDate(0, 1-o.Months, 0)
	bySource, first := map[string]map[time.Time]Mark{}, map[string]time.Time{}
	since := map[string]time.Time{}
	for _, m := range marks {
		at := parseMonth(m.Month)
		if at.IsZero() || at.After(now) {
			continue
		}
		if bySource[m.Source] == nil {
			bySource[m.Source] = map[time.Time]Mark{}
		}
		bySource[m.Source][at] = m
		first[m.Source] = earliest(first[m.Source], at)
		for _, sv := range m.Services {
			k := m.Source + ":" + sv.ID
			since[k] = earliest(since[k], sv.Since)
		}
	}
	var ages []int
	cohorts := map[time.Time]*Cohort{}
	for name, months := range bySource {
		for at, m := range months {
			prev, _, ok := before(months, at, first[name])
			if !ok || at.Before(from) {
				continue
			}
			_, left := diff(prev.Services, m.Services)
			for _, id := range left {
				s := Stop{Source: name, ID: id, Month: at, Stayed: -1}
				if start := since[s.Ref()]; !start.IsZero() {
					s.Stayed = days(start, prev.TakenAt)
					ages = append(ages, s.Stayed)
					i := slices.IndexFunc(out.Bands, func(b Band) bool { return b.Days == 0 || s.Stayed < b.Days })
					out.Bands[i].Count++
				}
				out.Stops = append(out.Stops, s)
			}
		}
		// Whoever left before the first mark is unknown: older cohorts would
		// look better than they were.
		seen := map[string]bool{}
		for _, m := range months {
			for _, sv := range m.Services {
				if seen[sv.ID] {
					continue
				}
				seen[sv.ID] = true
				start := since[name+":"+sv.ID]
				if start.IsZero() {
					continue
				}
				began := parseMonth(MonthKey(start, o.Loc))
				if began.Before(first[name]) || began.Before(from) {
					continue
				}
				c := cohorts[began]
				if c == nil {
					c = &Cohort{Month: began, Kept: make([]int, len(CohortAges))}
					cohorts[began] = c
				}
				c.Size++
				for i, age := range CohortAges {
					at := began.AddDate(0, age, 0)
					later, read := months[at]
					switch {
					case !read || at.Equal(now): // the current month is not over
						c.Kept[i] = -1
					case c.Kept[i] >= 0 && slices.ContainsFunc(later.Services, func(x Item) bool { return x.ID == sv.ID }):
						c.Kept[i]++
					}
				}
			}
		}
	}
	for _, c := range cohorts {
		out.Cohorts = append(out.Cohorts, *c)
	}
	slices.SortFunc(out.Cohorts, func(a, b Cohort) int { return b.Month.Compare(a.Month) })
	slices.SortFunc(out.Stops, func(a, b Stop) int {
		if c := b.Month.Compare(a.Month); c != 0 {
			return c
		}
		return strings.Compare(a.Ref(), b.Ref())
	})
	out.Dated, out.Median = len(ages), median(ages)
	return out
}
