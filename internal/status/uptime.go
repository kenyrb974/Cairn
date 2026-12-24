package status

import (
	"context"
	"math"
	"time"
)

// MaxGap is the longest silence still counted: past it, Cairn was not
// running and nothing is known about what happened.
const MaxGap = 5 * time.Minute

// Record notes the state of each component at a given time. The time since
// the previous record goes to the previous state.
func Record(ctx context.Context, st Store, states map[string]State, at time.Time) error {
	at = at.UTC().Truncate(time.Second)
	for id, state := range states {
		last, err := st.LastPeriod(ctx, id)
		if err != nil {
			return err
		}
		if last != nil {
			if !at.After(last.To) {
				continue // already recorded, by another console for example
			}
			if at.Sub(last.To) <= MaxGap {
				if err := st.ExtendPeriod(ctx, *last, at); err != nil {
					return err
				}
				if last.State == state {
					continue
				}
			}
		}
		if err := st.InsertPeriod(ctx, Period{Component: id, State: state, From: at, To: at}); err != nil {
			return err
		}
	}
	return nil
}

// Day is what was measured on one calendar day.
type Day struct {
	Date                  time.Time
	Up, Down, Maintenance time.Duration // Up includes degraded time
	Degraded              time.Duration
}

// Measured is the time that counts in the uptime.
func (d Day) Measured() time.Duration { return d.Up + d.Down }

// Days splits the periods of one component over the last n calendar days,
// oldest first, today included.
func Days(periods []Period, component string, n int, now time.Time, loc *time.Location) []Day {
	y, m, d := now.In(loc).Date()
	out := make([]Day, n)
	for i := range out {
		out[i].Date = time.Date(y, m, d-(n-1-i), 0, 0, 0, 0, loc)
	}
	end := time.Date(y, m, d+1, 0, 0, 0, 0, loc)
	for _, p := range periods {
		if p.Component != component || p.State == Unknown {
			continue
		}
		for i := range out {
			next := end
			if i+1 < n {
				next = out[i+1].Date
			}
			from, to := p.From, p.To
			if from.Before(out[i].Date) {
				from = out[i].Date
			}
			if to.After(next) {
				to = next
			}
			span := to.Sub(from)
			if span <= 0 {
				continue
			}
			switch p.State {
			case Down:
				out[i].Down += span
			case Maintenance:
				out[i].Maintenance += span
			case Degraded:
				out[i].Degraded += span
				out[i].Up += span
			default:
				out[i].Up += span
			}
		}
	}
	return out
}

// Uptime is the share of measured time without an outage, in percent,
// rounded down so that an outage never shows as 100. False when nothing
// was measured.
func Uptime(days []Day) (float64, bool) {
	var up, all time.Duration
	for _, d := range days {
		up += d.Up
		all += d.Measured()
	}
	if all == 0 {
		return 0, false
	}
	return math.Floor(float64(up)/float64(all)*10000) / 100, true
}
