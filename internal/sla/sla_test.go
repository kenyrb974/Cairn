package sla

import (
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/status"
)

var (
	paris = func() *time.Location {
		l, err := time.LoadLocation("Europe/Paris")
		if err != nil {
			panic(err)
		}
		return l
	}()
	nov  = time.Date(2026, 11, 1, 0, 0, 0, 0, paris)
	dec  = time.Date(2026, 12, 1, 0, 0, 0, 0, paris)
	late = dec.AddDate(0, 0, 10) // "now": November is over
	node = status.Component{ID: "c", Target: "node:p:eu:1"}
	base = Commitment{ID: "s", Name: "x", Target: 99_900, Components: []string{"c"}, Maintenance: true, Since: nov.AddDate(0, -3, 0)}
)

func at(day, hour, minute int) time.Time { return time.Date(2026, 11, day, hour, minute, 0, 0, paris) }

func period(st status.State, from, to time.Time) status.Period {
	return status.Period{Component: "c", State: st, From: from, To: to}
}

// around fills the month with "operational" except one span.
func around(st status.State, from, to time.Time) []status.Period {
	return []status.Period{period(status.Operational, nov, from), period(st, from, to), period(status.Operational, to, dec)}
}

func notice(kind status.Kind, from, to, created time.Time) status.Notice {
	n := status.Notice{ID: "n", Kind: kind, Components: []string{"c"}, StartsAt: from, CreatedAt: created, Public: true}
	if kind == status.KindIncident {
		n.Impact, n.ClosedAt = status.Down, &to
	} else {
		n.EndsAt = &to
	}
	return n
}

func compute(c Commitment, ps []status.Period, ns []status.Notice, es ...Exclusion) Result {
	return Compute(c, node, ps, ns, es, nov, dec, late)
}

func check(t *testing.T, name string, r Result, v Verdict, down, unmeasured, out time.Duration) {
	t.Helper()
	if r.Verdict != v || r.Down != down || r.Unmeasured != unmeasured || r.Excluded+r.Maintenance != out {
		t.Errorf("%s: %s down=%s unmeasured=%s out=%s, want %s %s %s %s", name, r.Verdict, r.Down, r.Unmeasured, r.Excluded+r.Maintenance, v, down, unmeasured, out)
	}
	if sum := r.Up + r.Down + r.Unmeasured + r.Excluded + r.Maintenance; !r.Ongoing && sum != r.To.Sub(r.From) {
		t.Errorf("%s: the classes add up to %s, not %s", name, sum, r.To.Sub(r.From))
	}
}

func TestVerdicts(t *testing.T) {
	// 30 days at 99.9 %: 43 min 12 s allowed.
	r := compute(base, around(status.Down, at(5, 10, 0), at(5, 10, 40)), nil)
	check(t, "40 min", r, Kept, 40*time.Minute, 0, 0)
	if r.Allowed != 43*time.Minute+12*time.Second || r.Left() != 3*time.Minute+12*time.Second {
		t.Errorf("allowed %s, left %s", r.Allowed, r.Left())
	}
	if a, ok := r.Availability(); !ok || a != 99_907 { // 99.9074, rounded down
		t.Errorf("availability %d", a)
	}
	check(t, "50 min", compute(base, around(status.Down, at(5, 10, 0), at(5, 10, 50)), nil), Missed, 50*time.Minute, 0, 0)

	// What was not measured is never counted as available.
	check(t, "one hour unknown", compute(base, around(status.Unknown, at(5, 10, 0), at(5, 11, 0)), nil), Incomplete, 0, time.Hour, 0)
	check(t, "ten minutes unknown", compute(base, around(status.Unknown, at(5, 10, 0), at(5, 10, 10)), nil), Kept, 0, 10*time.Minute, 0)
	check(t, "nothing measured", compute(base, nil, nil), Incomplete, 0, 720*time.Hour, 0)
	gap := []status.Period{period(status.Operational, nov, at(5, 0, 0)), period(status.Down, at(6, 0, 0), at(6, 1, 0)), period(status.Operational, at(6, 1, 0), dec)}
	check(t, "missed despite a gap", compute(base, gap, nil), Missed, time.Hour, 24*time.Hour, 0)
	if _, ok := compute(base, nil, nil).Availability(); ok {
		t.Error("an availability without any measure")
	}

	degraded := around(status.Degraded, at(5, 10, 0), at(5, 11, 0))
	check(t, "degraded", compute(base, degraded, nil), Kept, 0, 0, 0)
	strict := base
	strict.Degraded = true
	check(t, "degraded counts", compute(strict, degraded, nil), Missed, time.Hour, 0, 0)
}

func TestMaintenance(t *testing.T) {
	from, to := at(5, 2, 0), at(5, 4, 0)
	// Cairn notes states each minute: the measure ends a bit after.
	ps := around(status.Maintenance, from, to.Add(40*time.Second))
	tail := 2*time.Hour + 40*time.Second
	planned := []status.Notice{notice(status.KindMaintenance, from, to, from.Add(-72*time.Hour))}
	check(t, "excluded", compute(base, ps, planned), Kept, 0, 0, tail)

	c := base
	c.Maintenance = false
	check(t, "never excluded", compute(c, ps, planned), Missed, tail, 0, 0)
	c = base
	c.NoticeHours = 48
	check(t, "announced in time", compute(c, ps, planned), Kept, 0, 0, tail)
	c.NoticeHours = 96
	r := compute(c, ps, planned)
	check(t, "announced too late", r, Missed, tail, 0, 0)
	if len(r.Spans) != 1 || !r.Spans[0].Late || r.Spans[0].Notice != "n" {
		t.Errorf("spans: %+v", r.Spans)
	}
	planned[0].Public = false
	c.NoticeHours = 48
	check(t, "customers were not told", compute(c, ps, planned), Missed, tail, 0, 0)

	// Written after the fact: it does not hide the outage that came before.
	after := []status.Notice{notice(status.KindMaintenance, from, to, from.Add(time.Hour))}
	check(t, "written in the middle", compute(base, around(status.Down, from, to), after), Missed, time.Hour, 0, time.Hour)
	// Cancelled before it started.
	closed := from.Add(-time.Hour)
	planned[0].ClosedAt = &closed
	check(t, "cancelled", compute(base, around(status.Down, from, to), planned), Missed, 2*time.Hour, 0, 0)
}

func TestDeclaredOutage(t *testing.T) {
	// Declared at 11:00 with a start at 10:00; Cairn saw the VM running.
	ps := around(status.Down, at(5, 11, 0), at(5, 12, 0))
	inc := []status.Notice{notice(status.KindIncident, at(5, 10, 0), at(5, 12, 0), at(5, 11, 0))}
	check(t, "measures only", compute(base, ps, inc), Missed, time.Hour, 0, 0)
	c := base
	c.Declared = true
	r := compute(c, ps, inc)
	check(t, "from its start", r, Missed, 2*time.Hour, 0, 0)
	if r.Declared != time.Hour || len(r.Spans) != 2 || !r.Spans[0].Declared || r.Spans[1].Declared {
		t.Errorf("declared %s, spans %+v", r.Declared, r.Spans)
	}

	// Nothing measures this component: the rest of its time is unknown.
	manual := node
	manual.Target = status.TargetManual
	r = Compute(c, manual, ps, inc, nil, nov, dec, late)
	check(t, "manual", r, Missed, 2*time.Hour, 718*time.Hour, 0)
	check(t, "manual, no outage", Compute(c, manual, around(status.Operational, nov, dec), nil, nil, nov, dec, late), Incomplete, 0, 720*time.Hour, 0)
}

func TestExclusions(t *testing.T) {
	ps := around(status.Down, at(5, 10, 0), at(5, 12, 0))
	e := Exclusion{ID: "e", Commitment: "s", From: at(5, 10, 0), To: at(5, 11, 30), Reason: "coupure du quartier"}
	r := compute(base, ps, nil, e)
	check(t, "part of it", r, Kept, 30*time.Minute, 0, 90*time.Minute)
	if r.Spans[0].Reason != e.Reason {
		t.Errorf("spans: %+v", r.Spans)
	}
	other, removed, elsewhere := e, e, e
	other.Commitment = "z"
	removed.RemovedAt = &late
	elsewhere.Components = []string{"d"}
	check(t, "not ours", compute(base, ps, nil, other, removed, elsewhere), Missed, 2*time.Hour, 0, 0)
}

func TestWindow(t *testing.T) {
	// Running month: the allowance is that of the whole month.
	now := at(11, 0, 0)
	ps := []status.Period{period(status.Operational, nov, at(4, 0, 0)), period(status.Down, at(4, 0, 0), at(4, 0, 30)), period(status.Operational, at(4, 0, 30), now.Add(-time.Minute))}
	r := Compute(base, node, ps, nil, nil, nov, dec, now)
	check(t, "running", r, Kept, 30*time.Minute, 0, 0)
	if !r.Ongoing || r.Left() != 13*time.Minute+12*time.Second {
		t.Errorf("ongoing %t, left %s", r.Ongoing, r.Left())
	}
	// Cairn stopped an hour ago: that hour is not known.
	check(t, "stopped", Compute(base, node, ps, nil, nil, nov, dec, now.Add(time.Hour)), Incomplete, 30*time.Minute, 61*time.Minute, 0)

	c := base
	c.Since = at(16, 0, 0)
	r = compute(c, around(status.Down, at(5, 10, 0), at(5, 12, 0)), nil)
	check(t, "outage before the commitment", r, Kept, 0, 0, 0)
	if r.To.Sub(r.From) != 15*24*time.Hour {
		t.Errorf("window %s", r.To.Sub(r.From))
	}
	c.Since = late
	if r := compute(c, nil, nil); r.Verdict != Nothing {
		t.Errorf("not started: %s", r.Verdict)
	}

	// Months follow the local calendar, clock changes included.
	from, to := Month(time.Date(2026, 10, 31, 23, 30, 0, 0, time.UTC), paris)
	if !from.Equal(nov) || !to.Equal(dec) {
		t.Errorf("month %s - %s", from, to)
	}
	if from, to = Month(at(1, 0, 0).AddDate(0, 0, -5), paris); to.Sub(from) != 745*time.Hour {
		t.Errorf("October lasts %s", to.Sub(from))
	}
	if Overall([]Result{{Verdict: Kept}, {Verdict: Incomplete}, {Verdict: Nothing}}) != Incomplete || Overall(nil) != Nothing {
		t.Error("overall")
	}
}

func TestParseTarget(t *testing.T) {
	for in, want := range map[string]int{"99,9": 99_900, "99.95 %": 99_950, " 100 ": 100_000, "99": 99_000, "99,999": 99_999} {
		if got, err := ParseTarget(in); err != nil || got != want {
			t.Errorf("%q = %d, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "abc", "101", "100,1", "12", "-99", "99,9999", "9e1", ",9"} {
		if got, err := ParseTarget(in); err == nil {
			t.Errorf("%q accepted: %d", in, got)
		}
	}
	for in, want := range map[int]string{99_900: "99,90 %", 99_950: "99,95 %", 99_999: "99,999 %", 100_000: "100,00 %", 99_005: "99,005 %"} {
		if got := Percent(in); got != want {
			t.Errorf("%d = %s, want %s", in, got, want)
		}
	}
}
