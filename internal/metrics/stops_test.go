package metrics_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// panel is a system that says how long its servers have been on, and why
// they stopped.
type panel struct {
	list  []core.Usage
	cause core.StopCause
	err   error
	asked [][2]time.Time
}

func (p *panel) Usage(context.Context) ([]core.Usage, error) { return p.list, nil }

func (p *panel) StopCause(_ context.Context, _ core.SourceRef, from, to time.Time) (core.StopCause, error) {
	p.asked = append(p.asked, [2]time.Time{from, to})
	return p.cause, p.err
}

func TestStops(t *testing.T) {
	ctx, st := context.Background(), memory.New()
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	ref := core.SourceRef{System: "pterodactyl", Instance: "eu", ID: "1"}
	p := &panel{cause: core.StopUnexpected}
	r := &metrics.Recorder{Store: st, Now: func() time.Time { return now }, Logf: t.Logf, Meters: func() map[string]core.Meter { return map[string]core.Meter{"eu": p} }}
	var booted time.Time
	look := func(down bool, memory int64) []metrics.Stop {
		t.Helper()
		u := core.Usage{Ref: ref, Kind: core.UsageServer, Name: "survie", Host: "eu-1", DiskUsed: 1, DiskTotal: 10, Down: down}
		if !down {
			u.Uptime, u.MemUsed, u.MemTotal = now.Sub(booted), memory, 100
		}
		p.list = []core.Usage{u}
		if err := r.Record(ctx); err != nil {
			t.Fatal(err)
		}
		if err := r.Explain(ctx); err != nil {
			t.Fatal(err)
		}
		gone, cancel := context.WithCancel(ctx)
		cancel()
		_ = r.Explain(gone) // out of time: not counted as a try
		list, err := st.Stops(ctx, now.Add(-metrics.KeepStops))
		if err != nil {
			t.Fatal(err)
		}
		now = now.Add(metrics.Every)
		return list
	}

	booted = now.Add(-time.Hour)
	look(false, 40)
	if list := look(false, 97); len(list) != 0 {
		t.Fatalf("on all along: %+v", list)
	}
	up := now.Add(-metrics.Every)
	booted = now.Add(-time.Minute)
	list := look(false, 40)
	if len(list) != 1 || !list[0].From.Equal(up) || !list[0].Started.Equal(booted) || list[0].Memory == nil || *list[0].Memory != 97 || list[0].Cause != "" || !list[0].Pending() {
		t.Fatalf("restarted: %+v", list)
	}
	if len(p.asked) != 0 {
		t.Error("asked before the panel can know")
	}
	if list = look(false, 40); len(list) != 1 || list[0].Cause != core.StopUnexpected || len(p.asked) != 1 {
		t.Fatalf("cause: %+v, asked %d times", list, len(p.asked))
	}
	look(false, 40)
	if len(p.asked) != 1 {
		t.Error("asked again for a cause already known")
	}

	// Off for a while, then on: one stop. Its system no longer answers.
	p.err = errors.New("timeout")
	for range 4 {
		list = look(true, 0)
	}
	if len(list) != 2 || !list[0].Started.IsZero() || list[0].Cause != "" || list[0].Pending() {
		t.Fatalf("off: %+v", list)
	}
	now = now.Add(48 * time.Hour) // long after
	booted = now.Add(-time.Minute)
	if list = look(false, 40); len(list) != 2 || !list[0].Started.Equal(booted) {
		t.Fatalf("on again: %+v", list)
	}
	if list = look(false, 40); len(list) != 2 {
		t.Fatalf("counted twice: %+v", list)
	}

	// Cairn was off for two days: what happened meanwhile is not told.
	now = now.Add(48 * time.Hour)
	booted = now.Add(-time.Minute)
	if list = look(false, 40); len(list) != 2 {
		t.Fatalf("after a silence: %+v", list)
	}
	booted = now.Add(-time.Minute)
	if list = look(false, 40); len(list) != 3 {
		t.Fatalf("after that: %+v", list)
	}
}

func TestRecurring(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Skip(err)
	}
	day := time.Date(2026, 3, 1, 3, 2, 0, 0, time.UTC)
	full := 98.0
	stop := func(id string, at time.Time, cause core.StopCause) metrics.Stop {
		return metrics.Stop{Ref: core.SourceRef{System: "pterodactyl", Instance: "eu", ID: id}, Name: "s" + id, Host: "eu-1", From: at.Add(-time.Minute), Seen: at.Add(time.Minute), Started: at, Cause: cause}
	}
	var list []metrics.Stop
	for i := range 3 { // each night, with all the others
		at := day.AddDate(0, 0, i)
		s := stop("1", at, core.StopUnexpected)
		s.Memory = &full
		list = append(list, s, stop("2", at.Add(time.Minute), core.StopUnexpected), stop("3", at.Add(2*time.Minute), ""))
	}
	noon := day.Add(9 * time.Hour)
	list = append(list, stop("4", noon, core.StopUnexpected), stop("4", noon.Add(5*time.Minute), core.StopUnexpected), stop("4", noon.Add(9*time.Minute), core.StopUnexpected),
		stop("5", noon, core.StopAsked), stop("5", noon.Add(time.Hour), core.StopPlanned))
	got := map[string]metrics.StopReport{}
	for _, r := range metrics.Recurring(list, paris) {
		got[r.Ref.ID] = r
	}
	if r := got["1"]; !r.Often() || r.Unexpected != 3 || r.MemoryFull != 3 || r.Together != 3 || r.Short != 0 || !r.Daily || r.Hour != 4*time.Hour+2*time.Minute {
		t.Errorf("each night: %+v", r)
	}
	if r := got["3"]; r.Often() || r.Unknown != 3 || r.Daily {
		t.Errorf("unknown cause: %+v", r)
	}
	if r := got["4"]; !r.Often() || r.Short != 2 || r.Together != 0 || r.Daily {
		t.Errorf("in a loop: %+v", r)
	}
	if r := got["5"]; r.Often() || r.Wanted != 2 || r.Unexpected != 0 {
		t.Errorf("wanted: %+v", r)
	}
}
