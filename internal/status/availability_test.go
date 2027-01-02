package status

import (
	"testing"
	"time"
)

func TestAvailability(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	const day = 24 * time.Hour
	periods := []Period{
		// a: measured for 10 days, two outages, one of them within MaxGap of itself.
		{"a", Operational, ago(10 * day), ago(5 * day)},
		{"a", Down, ago(5 * day), ago(5*day - 10*time.Minute)},
		{"a", Down, ago(5*day - 12*time.Minute), ago(5*day - 30*time.Minute)},
		{"a", Operational, ago(5*day - 30*time.Minute), ago(2 * time.Hour)},
		{"a", Down, ago(2 * time.Hour), ago(time.Hour)},
		{"a", Degraded, ago(time.Hour), now},
		// b: down with a, then alone; its maintenance and silence do not count.
		{"b", Maintenance, ago(9 * day), ago(8 * day)},
		{"b", Unknown, ago(8 * day), ago(2 * time.Hour)},
		{"b", Down, ago(90 * time.Minute), ago(30 * time.Minute)},
		{"b", Operational, ago(30 * time.Minute), now},
		{"hidden", Down, ago(day), now},
	}
	d, h := HourOf(ago(3 * time.Hour))
	old, _ := HourOf(ago(6 * day))
	times := []Times{
		{Component: "a", Day: d, Hours: map[string]Took{h: {2, 100_000}}},
		{Component: "a", Day: old, Hours: map[string]Took{"3": {2, 300_000}}},
		{Component: "hidden", Day: d, Hours: map[string]Took{h: {9, 9_000_000}}},
	}
	got := map[string]Span{}
	for _, s := range Availability([]string{"a", "b", "never"}, periods, times, now) {
		got[s.Window.Key] = s
	}
	s := got["24h"]
	// a: 23 h up, 1 h down. b: 30 min up, 1 h down. In all 23.5 h of 25.5 h.
	if s.Measured != 2 || s.Uptime != 92156 || s.Up != 23*time.Hour/2+15*time.Minute || s.Down != time.Hour {
		t.Errorf("24h: %+v", s)
	}
	if s.Outages != 1 || s.Mean != 90*time.Minute { // they overlap
		t.Errorf("24h outages: %d of %s", s.Outages, s.Mean)
	}
	if s.Since != nil || s.Took != 50*time.Millisecond {
		t.Errorf("24h: since %v, took %s", s.Since, s.Took)
	}
	s = got["7d"]
	if s.Outages != 2 || s.Mean != time.Hour || s.Took != 100*time.Millisecond {
		t.Errorf("7d: %+v", s)
	}
	s = got["12m"]
	if s.Since == nil || !s.Since.Equal(ago(10*day)) || s.Outages != 2 {
		t.Errorf("12m: %+v", s)
	}

	// One second in a year must not read 100 %.
	year := []Period{{"a", Operational, ago(360 * day), ago(day)}, {"a", Down, ago(day), ago(day - time.Second)}, {"a", Operational, ago(day - time.Second), now}}
	if s := Availability([]string{"a"}, year, nil, now)[4]; s.Uptime != 99_999 || s.Outages != 1 {
		t.Errorf("a second: %+v", s)
	}
	for _, s := range Availability([]string{"a"}, nil, nil, now) {
		if s.Measured != 0 || s.Uptime != 0 || s.Outages != 0 || s.Since != nil {
			t.Errorf("nothing measured: %+v", s)
		}
	}
}

func TestPageSite(t *testing.T) {
	for v, ok := range map[string]bool{"": true, "https://exemple.fr": true, "https://exemple.fr/aide": true, "http://exemple.fr": false, "exemple.fr": false, "javascript:alert(1)": false, "https://moi:mdp@exemple.fr": false, "https://": false} {
		if err := (Page{Title: "x", Site: v}).Validate(); (err == nil) != ok {
			t.Errorf("%q: %v", v, err)
		}
	}
}

func TestOutages(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	ago := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }
	periods := []Period{
		{Component: "a", State: Operational, From: ago(9000), To: ago(600)},
		{Component: "a", State: Down, From: ago(600), To: ago(598)},
		{Component: "b", State: Down, From: ago(599), To: ago(590)}, // overlaps
		{Component: "hidden", State: Down, From: ago(599), To: ago(500)},
		{Component: "a", State: Operational, From: ago(598), To: now},
		{Component: "b", State: Down, From: ago(3), To: now},
		{Component: "a", State: Down, From: ago(20000), To: ago(19000)}, // too old
		{Component: "c", State: Down, From: ago(4), To: ago(2)},
		{Component: "c", State: Operational, From: ago(2), To: now},
	}
	got := Outages([]string{"a", "b", "c"}, periods, ago(10000), now)
	if len(got) != 2 {
		t.Fatalf("got %d outages: %+v", len(got), got)
	}
	if o := got[0]; !o.Ongoing || len(o.Components) != 2 || !o.From.Equal(ago(4)) {
		t.Errorf("now: %+v", o)
	}
	if o := got[1]; o.Ongoing || o.To.Sub(o.From) != 10*time.Minute || len(o.Components) != 2 {
		t.Errorf("before: %+v", o)
	}
	// Back up for a moment: no longer going on.
	if got := Outages([]string{"c"}, periods, ago(100), now); len(got) != 1 || got[0].Ongoing {
		t.Errorf("over: %+v", got)
	}
}
