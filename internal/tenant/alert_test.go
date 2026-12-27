package tenant

import (
	"errors"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/metrics"
)

func TestNextAlarms(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	measured := func(at time.Time, disk float64, cpu ...float64) map[string]Usage {
		p := UsagePeriods[0]
		c := UsageCurve{Period: p.Key, Start: p.Start(at)}
		for i, x := range cpu {
			c.Points = append(c.Points, metrics.Point{At: c.Start.Add(time.Duration(i) * p.Slice), CPU: &metrics.Value{Avg: x, Max: 100}})
		}
		return map[string]Usage{"s": {At: at, Disk: &disk, Curves: []UsageCurve{c}}}
	}
	acc := Account{UsageAlerts: []UsageAlert{{Service: "s", Limits: map[string]int{AlertCPU: 80, AlertDisk: 90}}}}
	step := func(name string, usage map[string]Usage, open, all int, change bool) {
		t.Helper()
		next, changed := acc.NextAlarms(usage, now)
		n := 0
		for _, x := range next {
			if x.Until == nil {
				n++
			}
		}
		if n != open || len(next) != all || changed != change {
			t.Errorf("%s: %+v, changed %v", name, next, changed)
		}
		acc.UsageAlarms = next
		now = now.Add(5 * time.Minute)
	}
	step("calm", measured(now, 50, 10, 20), 0, 0, false)
	step("one slice only", measured(now, 50, 10, 95), 0, 0, false)
	step("old measure", measured(now.Add(-time.Hour), 95, 90, 90), 0, 0, false)
	step("no memory limit, processor above", measured(now, 50, 90, 95), 1, 1, true)
	step("still above", measured(now, 50, 90, 95), 1, 1, false)
	step("just under", measured(now, 50, 78, 77), 1, 1, false)
	step("old measure under", measured(now.Add(-time.Hour), 50, 10, 10), 1, 1, false)
	step("disk too", measured(now, 91, 90, 90), 2, 2, true)
	step("processor calm", measured(now, 88, 10, 10), 1, 2, true)
	step("again", measured(now, 88, 90, 90), 2, 3, true)
	acc.UsageAlerts[0].Limits[AlertDisk] = 95
	step("another limit", measured(now, 91, 90, 90), 1, 3, true)
	step("service no longer seen", nil, 1, 3, false)
	now = now.Add(alarmTTL)
	step("forgotten", nil, 0, 0, true)
}

func TestSetAlert(t *testing.T) {
	list, err := SetAlert(nil, UsageAlert{Service: "a", Limits: map[string]int{AlertCPU: 80}})
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	for _, n := range []int{-1, 0, 9, 101} {
		if _, err := SetAlert(list, UsageAlert{Service: "a", Limits: map[string]int{AlertCPU: n}}); !errors.Is(err, ErrLimit) {
			t.Errorf("%d: %v", n, err)
		}
	}
	if list, err = SetAlert(list, UsageAlert{Service: "a"}); err != nil || len(list) != 0 {
		t.Error(list, err)
	}
}
