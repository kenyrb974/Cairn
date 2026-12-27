package growth

import (
	"slices"
	"strings"
	"time"
)

// Month compares the end of a month with the end of the one before.
type Month struct {
	Month time.Time // first day, UTC
	// Known: every source in use that month was read. Otherwise nothing is
	// counted, rather than a total with a hole.
	Known bool
	// Compared: an earlier reading exists, so New and Lost mean something.
	Compared bool
	Current  bool
	// Since is the earlier month compared with, when it is not the one just
	// before (nothing was read in between).
	Since time.Time
	// Joined: sources read for the first time. What they hold is not "new".
	Joined []string

	Customers, NewCustomers, LostCustomers int
	Services, NewServices, LostServices    int
	base                                   int // customers before, in the compared sources
}

// LostPct is the share of the customers of the month before who left; -1
// when there was nobody to lose.
func (m Month) LostPct() float64 {
	if !m.Compared || m.base == 0 {
		return -1
	}
	return 100 * float64(m.LostCustomers) / float64(m.base)
}

// Departure is a customer who has no live service any more.
type Departure struct {
	Source, ID string
	Month      time.Time // when it was noticed
	Stayed     int       // days; -1: unknown
}

// Kept says how many of the customers of a past month are still here.
type Kept struct {
	From time.Time // zero: no past month to compare with
	Base int
	Kept int
}

func (k Kept) Pct() int {
	if k.Base == 0 {
		return 0
	}
	return (100*k.Kept + k.Base/2) / k.Base
}

// Band counts the customers by how long they have been here.
type Band struct {
	Label string
	Days  int // upper bound, excluded; 0: none
	Count int
}

// bands in days: 30.4 days a month.
var bands = []Band{{Label: "Moins d'un mois", Days: 30}, {Label: "1 à 3 mois", Days: 91}, {Label: "3 à 6 mois", Days: 183},
	{Label: "6 à 12 mois", Days: 365}, {Label: "1 à 2 ans", Days: 730}, {Label: "Plus de 2 ans"}}

type Report struct {
	Months     []Month
	First      time.Time   // the oldest month known, whatever the period
	Last       *Month      // the newest known month of the period
	Kept       Kept        // over the period
	Bands      []Band      // customers of the newest month
	Dated      int         // how many of them have a known start
	Median     int         // days, of those
	Departures []Departure // over the period, newest first
	LeftMedian int         // days stayed by those who left; -1: unknown
}

// Options of Build.
type Options struct {
	Now     time.Time
	Loc     *time.Location
	Months  int      // length of the period, the current month included
	Sources []string // in use now (Sources)
}

// Build computes the period from the marks, oldest first.
func Build(marks []Mark, o Options) Report {
	rep := Report{LeftMedian: -1, Median: -1}
	now := parseMonth(MonthKey(o.Now, o.Loc))
	bySource := map[string]map[time.Time]Mark{}
	first, last := map[string]time.Time{}, map[string]time.Time{}
	since := map[string]time.Time{} // source + customer -> earliest known start
	for _, m := range marks {
		at := parseMonth(m.Month)
		if at.IsZero() || at.After(now) {
			continue
		}
		if bySource[m.Source] == nil {
			bySource[m.Source] = map[time.Time]Mark{}
			first[m.Source] = at
		}
		bySource[m.Source][at] = m
		first[m.Source] = earliest(first[m.Source], at)
		if at.After(last[m.Source]) {
			last[m.Source] = at
		}
		rep.First = earliest(rep.First, at)
		for _, c := range m.Customers {
			k := m.Source + " " + c.ID
			since[k] = earliest(since[k], c.Since)
		}
	}
	names := make([]string, 0, len(bySource))
	for name := range bySource {
		names = append(names, name)
		if slices.Contains(o.Sources, name) {
			last[name] = now // still in use: a missing month is a hole
		}
	}
	slices.Sort(names)

	from := now.AddDate(0, 1-o.Months, 0)
	var stayed []int
	for at := from; !at.After(now); at = at.AddDate(0, 1, 0) {
		row := Month{Month: at, Current: at.Equal(now)}
		var in []string
		row.Known = true
		for _, name := range names {
			if at.Before(first[name]) || at.After(last[name]) {
				continue
			}
			in = append(in, name)
			if _, ok := bySource[name][at]; !ok {
				row.Known = false
			}
		}
		if row.Known = row.Known && len(in) > 0; !row.Known {
			rep.Months = append(rep.Months, row)
			continue
		}
		for _, name := range in {
			m := bySource[name][at]
			row.Customers += len(m.Customers)
			row.Services += len(m.Services)
			prev, prevAt, ok := before(bySource[name], at, first[name])
			if !ok {
				if at.After(rep.First) {
					row.Joined = append(row.Joined, name)
				}
				continue
			}
			row.Compared = true
			if prevAt.Before(at.AddDate(0, -1, 0)) {
				row.Since = earliest(row.Since, prevAt)
			}
			row.base += len(prev.Customers)
			came, left := diff(prev.Customers, m.Customers)
			row.NewCustomers += len(came)
			row.LostCustomers += len(left)
			cs, ls := diff(prev.Services, m.Services)
			row.NewServices += len(cs)
			row.LostServices += len(ls)
			for _, id := range left {
				d := Departure{Source: name, ID: id, Month: at, Stayed: -1}
				if s := since[name+" "+id]; !s.IsZero() {
					// Seen for the last time in prev: it left after that.
					d.Stayed = days(s, prev.TakenAt)
					stayed = append(stayed, d.Stayed)
				}
				rep.Departures = append(rep.Departures, d)
			}
		}
		rep.Months = append(rep.Months, row)
	}
	slices.SortStableFunc(rep.Departures, func(a, b Departure) int {
		if c := b.Month.Compare(a.Month); c != 0 {
			return c
		}
		return strings.Compare(a.Source+a.ID, b.Source+b.ID)
	})
	rep.LeftMedian = median(stayed)

	var known []Month
	for i := range rep.Months {
		if rep.Months[i].Known {
			known = append(known, rep.Months[i])
			rep.Last = &rep.Months[i]
		}
	}
	if rep.Last == nil {
		return rep
	}

	start := known[0].Month
	if start.Before(rep.Last.Month) {
		rep.Kept.From = start
	}
	rep.Bands = slices.Clone(bands)
	var ages []int
	for _, name := range names {
		m, ok := bySource[name][rep.Last.Month]
		if !ok {
			continue
		}
		for _, c := range m.Customers {
			s := since[name+" "+c.ID]
			if s.IsZero() {
				continue
			}
			age := days(s, m.TakenAt)
			ages = append(ages, age)
			i := slices.IndexFunc(rep.Bands, func(b Band) bool { return b.Days == 0 || age < b.Days })
			rep.Bands[i].Count++
		}
		if base, ok := bySource[name][start]; ok && !rep.Kept.From.IsZero() {
			_, left := diff(base.Customers, m.Customers)
			rep.Kept.Base += len(base.Customers)
			rep.Kept.Kept += len(base.Customers) - len(left)
		}
	}
	rep.Dated, rep.Median = len(ages), median(ages)
	return rep
}

func before(m map[time.Time]Mark, at, first time.Time) (Mark, time.Time, bool) {
	for p := at.AddDate(0, -1, 0); !p.Before(first); p = p.AddDate(0, -1, 0) {
		if prev, ok := m[p]; ok {
			return prev, p, true
		}
	}
	return Mark{}, time.Time{}, false
}

// diff returns the identifiers that came and those that left.
func diff(old, cur []Item) (came, left []string) {
	was, is := map[string]bool{}, map[string]bool{}
	for _, i := range old {
		was[i.ID] = true
	}
	for _, i := range cur {
		is[i.ID] = true
		if !was[i.ID] {
			came = append(came, i.ID)
		}
	}
	for _, i := range old {
		if !is[i.ID] {
			left = append(left, i.ID)
		}
	}
	return came, left
}

func days(from, to time.Time) int { return max(0, int(to.Sub(from).Hours()/24)) }

// median of a list, -1 when it is empty.
func median(list []int) int {
	if len(list) == 0 {
		return -1
	}
	slices.Sort(list)
	n := len(list)
	if n%2 == 1 {
		return list[n/2]
	}
	return (list[n/2-1] + list[n/2]) / 2
}

// ServiceLoss is the share of the services that end each month, in percent,
// over the finished months of the report. It is false when there is nothing
// to compare.
func (r Report) ServiceLoss() (float64, bool) {
	lost, before := 0, 0
	for _, m := range r.Months {
		if m.Compared && !m.Current && len(m.Joined) == 0 {
			lost += m.LostServices
			before += m.Services - m.NewServices + m.LostServices
		}
	}
	if before == 0 {
		return 0, false
	}
	return 100 * float64(lost) / float64(before), true
}
