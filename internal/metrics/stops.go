package metrics

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// The stops of machines, found by comparing how long each one has been on
// from one measure to the next. Two stops between two measures count as
// one: what is counted is a minimum.

const (
	// KeepStops is how long a stop is kept.
	KeepStops = 90 * 24 * time.Hour
	// stopGap: after a longer silence, Cairn cannot tell what happened.
	stopGap = 24 * time.Hour
	// stopSlack absorbs what a clock and an answer may be late by.
	stopSlack = 30 * time.Second
	// causeWait: a node sends its panel what people did once a minute.
	causeWait  = 2 * time.Minute
	causeTries = 3
	// causeRound is how many causes are looked for each time.
	causeRound = 20
)

// Stop is a machine that stopped. It was on at From, and seen off, or on
// again, at Seen.
type Stop struct {
	Ref     core.SourceRef `json:"ref" bson:"ref"`
	Kind    string         `json:"kind" bson:"kind"`
	Name    string         `json:"name" bson:"name"`
	Host    string         `json:"host,omitempty" bson:"host,omitempty"`
	From    time.Time      `json:"from" bson:"from"`
	Seen    time.Time      `json:"seen" bson:"seen"`
	Started time.Time      `json:"started,omitzero" bson:"started,omitempty"` // zero: still off
	// Memory is the share used at the last measure before, in percent.
	Memory *float64 `json:"memory_pct,omitempty" bson:"memory,omitempty"`

	Cause core.StopCause `json:"cause,omitempty" bson:"cause,omitempty"` // empty: not known
	Tries int            `json:"-" bson:"tries,omitempty"`
}

// At is the closest known moment of the stop.
func (s Stop) At() time.Time {
	if !s.Started.IsZero() {
		return s.Started
	}
	return s.Seen
}

// Pending tells that the cause is still being looked for.
func (s Stop) Pending() bool { return s.Cause == "" && s.Tries < causeTries }

// StopStore keeps the stops.
type StopStore interface {
	// SaveStops adds stops, or replaces those of the same machine and the
	// same From.
	SaveStops(ctx context.Context, list []Stop) error
	// Stops lists what stopped since a time, newest first.
	Stops(ctx context.Context, since time.Time) ([]Stop, error)
}

// stops compares what machines say with their last measure, and writes in
// the new ones when they were last seen on.
func (r *Recorder) stops(ctx context.Context, usages []core.Usage, list []Sample) ([]Stop, error) {
	ss, ok := r.Store.(StopStore)
	if !ok || len(usages) == 0 {
		return nil, nil
	}
	now := r.Now()
	recent, err := r.Store.UsageNow(ctx, now.Add(-KeepRecent))
	if err != nil {
		return nil, err
	}
	known, err := ss.Stops(ctx, now.Add(-KeepRecent))
	if err != nil {
		return nil, err
	}
	before, at := map[string]Sample{}, map[string]int{}
	for _, x := range recent {
		before[x.Ref.String()] = x
	}
	for i, x := range list {
		at[x.Ref.String()] = i
		list[i].Started, list[i].SeenUp = before[x.Ref.String()].Started, before[x.Ref.String()].SeenUp
	}
	var out []Stop
	for _, u := range usages {
		key := u.Ref.String()
		old := before[key]
		seen := u.At.UTC().Truncate(time.Millisecond)
		var started time.Time
		if !u.Down {
			started = seen.Add(-u.Uptime).Truncate(time.Millisecond)
		}
		if i, ok := at[key]; ok && !u.Down {
			if again := started.Sub(old.Started).Abs() > stopSlack; again || old.Started.IsZero() {
				list[i].Started = started
			}
			list[i].SeenUp = seen
		}
		if old.SeenUp.IsZero() || !u.Down && (!started.After(old.SeenUp.Add(-stopSlack)) || started.Sub(old.Started) <= stopSlack) {
			continue // first seen, or on all along
		}
		if i := slices.IndexFunc(known, func(x Stop) bool { return x.Ref == u.Ref && x.From.Equal(old.SeenUp) }); i >= 0 {
			if s := known[i]; !u.Down && s.Started.IsZero() {
				s.Started = started
				out = append(out, s)
			}
			continue
		}
		if seen.Sub(old.SeenUp) <= stopGap {
			out = append(out, Stop{Ref: u.Ref, Kind: u.Kind, Name: u.Name, Host: u.Host, From: old.SeenUp, Seen: seen, Started: started, Memory: old.Memory})
		}
	}
	return out, nil
}

func (r *Recorder) saveStops(ctx context.Context, fresh []Stop) error {
	ss, ok := r.Store.(StopStore)
	if !ok || len(fresh) == 0 {
		return nil
	}
	return ss.SaveStops(ctx, fresh)
}

// Explain looks for the cause of the stops found a moment ago. Apart from
// Record, whose time the panels may use up.
func (r *Recorder) Explain(ctx context.Context) error {
	ss, ok := r.Store.(StopStore)
	if !ok {
		return nil
	}
	list, err := ss.Stops(ctx, r.Now().Add(-stopGap))
	if err != nil {
		return err
	}
	meters := r.Meters()
	asked := 0
	for _, s := range list {
		if !s.Pending() || r.Now().Sub(s.Seen) < causeWait {
			continue
		}
		cause, err := cause(ctx, meters, s)
		if ctx.Err() != nil {
			return nil // no fault of the system: the rest waits for the next time
		}
		s.Cause, s.Tries = cause, s.Tries+1
		if err != nil && !s.Pending() {
			r.Logf("cause de l'arrêt de %s non lue : %v", s.Ref, err)
		}
		if err := ss.SaveStops(ctx, []Stop{s}); err != nil {
			return err
		}
		if asked++; asked == causeRound {
			break
		}
	}
	return nil
}

func cause(ctx context.Context, meters map[string]core.Meter, s Stop) (core.StopCause, error) {
	var last error
	for _, name := range slices.Sorted(maps.Keys(meters)) {
		sr, ok := meters[name].(core.StopReader)
		if !ok {
			continue
		}
		c, cancel := context.WithTimeout(ctx, 15*time.Second)
		cause, err := sr.StopCause(c, s.Ref, s.From.Add(-stopSlack), s.Seen)
		cancel()
		if err == nil {
			return cause, nil
		}
		if !errors.Is(err, core.ErrNotMine) {
			last = err
		}
	}
	return "", last
}
