package metrics

import (
	"context"
	"fmt"
	"maps"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// Recorder measures the machines at regular intervals.
type Recorder struct {
	Store  Store
	Meters func() map[string]core.Meter // by source; asked each time, as settings change
	Now    func() time.Time
	Logf   func(format string, args ...any)
	After  func(ctx context.Context) // called after each round (nil: nothing)

	counters map[string]counters // by reference
	failing  map[string]bool     // by source, to log a failure once
}

type counters struct {
	at      time.Time
	in, out *int64
}

// Run measures until ctx ends.
func (r *Recorder) Run(ctx context.Context) {
	t := time.NewTicker(Every)
	defer t.Stop()
	for {
		r.tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// tick measures once. A panic in it does not stop Cairn.
func (r *Recorder) tick(ctx context.Context) {
	defer func() {
		if v := recover(); v != nil {
			r.Logf("mesures : erreur interne : %v\n%s", v, debug.Stack())
		}
	}()
	c, cancel := context.WithTimeout(ctx, Every/2)
	defer cancel()
	if err := r.Record(c); err != nil && ctx.Err() == nil {
		r.Logf("mesures non enregistrées : %v", err)
	}
	c, cancelCauses := context.WithTimeout(ctx, Every/3)
	defer cancelCauses()
	if err := r.Explain(c); err != nil && ctx.Err() == nil {
		r.Logf("causes des arrêts non lues : %v", err)
	}
	if r.After != nil && ctx.Err() == nil {
		r.After(ctx)
	}
}

// Record asks every source and saves what they answer. A source that
// fails does not stop the others: its failure is logged once.
func (r *Recorder) Record(ctx context.Context) error {
	meters := r.Meters()
	names := slices.Sorted(maps.Keys(meters))
	type answer struct {
		list []core.Usage
		err  error
		at   time.Time
	}
	answers := make([]answer, len(names))
	limited, cancel := context.WithTimeout(ctx, answerTime) // keeps time to save
	defer cancel()
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() {
			defer func() {
				if v := recover(); v != nil {
					answers[i].err = fmt.Errorf("erreur interne : %v", v)
				}
			}()
			answers[i].list, answers[i].err = meters[name].Usage(limited)
			answers[i].at = r.Now()
		})
	}
	wg.Wait()
	if ctx.Err() != nil && len(names) > 0 && !slices.ContainsFunc(answers, func(a answer) bool { return a.err == nil }) {
		return ctx.Err()
	}
	now := r.Now().UTC().Truncate(time.Millisecond)
	if r.failing == nil {
		r.failing, r.counters = map[string]bool{}, map[string]counters{}
	}
	maps.DeleteFunc(r.failing, func(name string, _ bool) bool { return meters[name] == nil })
	maps.DeleteFunc(r.counters, func(_ string, c counters) bool { return now.Sub(c.at) > maxGap })
	var out, extra []Sample
	var usages []core.Usage // those that say whether the machine is on
	for i, name := range names {
		a := answers[i]
		switch {
		case a.err != nil && !r.failing[name]:
			r.Logf("mesures de %s : %v", name, a.err)
		case a.err == nil && r.failing[name]:
			r.Logf("mesures de %s : de nouveau lues", name)
		}
		r.failing[name] = a.err != nil
		if a.err != nil {
			continue
		}
		for _, u := range a.list {
			if (u.Uptime > 0 || u.Down) && !u.Extra {
				if u.At.IsZero() {
					u.At = a.at
				}
				usages = append(usages, u)
			}
			if s, ok := r.sample(u, a.at); ok {
				if u.Extra {
					extra = append(extra, s)
				} else {
					out = append(out, s)
				}
			}
		}
	}
	out = complete(out, extra)
	stops, err := r.stops(ctx, usages, out)
	if err != nil {
		r.Logf("arrêts des machines non lus : %v", err)
	}
	if len(out) > 0 {
		if err := r.Store.SaveUsage(ctx, out); err != nil {
			return err // the same stops are found again next time
		}
	}
	return r.saveStops(ctx, stops)
}

// complete adds to each machine the values only the extra measures hold. A
// machine that nothing else measured is added whole.
func complete(list, extra []Sample) []Sample {
	at := map[string]int{}
	for i, s := range list {
		at[s.Ref.String()] = i
	}
	for _, x := range extra {
		i, ok := at[x.Ref.String()]
		if !ok {
			at[x.Ref.String()] = len(list)
			list = append(list, x)
			continue
		}
		s := &list[i]
		if s.CPU == nil {
			s.CPU = x.CPU
		}
		if s.Memory == nil {
			s.Memory, s.MemoryUsed, s.MemoryTotal = x.Memory, x.MemoryUsed, x.MemoryTotal
		}
		if s.Disk == nil {
			s.Disk, s.DiskUsed, s.DiskTotal = x.Disk, x.DiskUsed, x.DiskTotal
		}
		if s.NetIn == nil && s.NetOut == nil {
			s.NetIn, s.NetOut = x.NetIn, x.NetOut
		}
		if s.CPUTemp == nil {
			s.CPUTemp = x.CPUTemp
		}
		if s.DiskTemp == nil {
			s.DiskTemp = x.DiskTemp
		}
		if s.Power == nil {
			s.Power = x.Power
		}
		if x.Checked {
			s.Checked = true
			for _, f := range x.Faults {
				if !slices.Contains(s.Faults, f) {
					s.Faults = append(s.Faults, f)
				}
			}
		}
		if s.Players == nil {
			s.Players, s.PlayersMax = x.Players, x.PlayersMax
		}
	}
	return list
}

// answerTime is how long a source may take.
const answerTime = 2 * time.Minute

// maxGap: a counter older than this says nothing of the present rate.
const maxGap = 3 * Every

// sample turns an answer into a measure; false when it holds no value. The
// time is that of the measure itself, or a rate would be wrong.
func (r *Recorder) sample(u core.Usage, now time.Time) (Sample, bool) {
	if !u.At.IsZero() {
		now = u.At
	}
	now = now.UTC().Truncate(time.Millisecond)
	s := Sample{Ref: u.Ref, Kind: u.Kind, Name: u.Name, Host: u.Host, At: now, NetIn: u.NetIn, NetOut: u.NetOut, CPUTemp: u.CPUTemp, DiskTemp: u.DiskTemp, Players: u.Players, PlayersMax: u.PlayersMax,
		Power: u.Power, Faults: u.Faults, Checked: u.Checked}
	if u.CPU != nil {
		v := clamp(*u.CPU * 100)
		s.CPU = &v
	}
	if u.MemTotal > 0 {
		s.MemoryUsed, s.MemoryTotal, s.Memory = u.MemUsed, u.MemTotal, share(u.MemUsed, u.MemTotal)
	}
	if u.DiskTotal > 0 {
		s.DiskUsed, s.DiskTotal, s.Disk = u.DiskUsed, u.DiskTotal, share(u.DiskUsed, u.DiskTotal)
	}
	if u.NetInTotal != nil || u.NetOutTotal != nil {
		key := u.Ref.String()
		if old, ok := r.counters[key]; ok {
			s.NetIn, s.NetOut = rate(old.in, u.NetInTotal, now.Sub(old.at)), rate(old.out, u.NetOutTotal, now.Sub(old.at))
		}
		r.counters[key] = counters{now, u.NetInTotal, u.NetOutTotal}
	}
	return s, s.Checked || s.Values() != [Fields]*float64{}
}

// rate is nil without a previous value, or when the counter went back: the
// machine restarted in between.
func rate(before, after *int64, d time.Duration) *float64 {
	if before == nil || after == nil || *after < *before || d <= 0 {
		return nil
	}
	v := float64(*after-*before) / d.Seconds()
	return &v
}

func share(used, total int64) *float64 {
	v := clamp(float64(used) / float64(total) * 100)
	return &v
}

func clamp(v float64) float64 { return min(max(v, 0), 100) }
