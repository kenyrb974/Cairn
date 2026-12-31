package mongostore

import (
	"context"
	"fmt"
	"math"
	"os"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/metrics"
)

func TestMetrics(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" || os.Getenv("CAIRN_TEST_MONGO_DB") != "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set, or a single database allowed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_%d", time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = s.db.Drop(ctx)
		_ = s.Close(ctx)
	}()
	// Close to now, or MongoDB would delete the documents; across a month.
	now := time.Now().UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).Add(-time.Hour)
	ref := core.SourceRef{System: "proxmox", Instance: "pve", ID: "storage/pve1/a.b$c"}
	other := core.SourceRef{System: "proxmox", Instance: "pve", ID: "2"}
	for i := range 24 { // two hours, five minutes apart
		v, at := float64(i), start.Add(time.Duration(i)*metrics.Every)
		list := []metrics.Sample{{Ref: ref, Kind: core.UsageVM, Name: "a", At: at, CPU: &v, MemoryTotal: 8}, {Ref: other, At: at}}
		if i%2 == 0 {
			list[0].Disk = &v
		}
		if err := s.SaveUsage(ctx, list); err != nil {
			t.Fatal(err)
		}
	}
	hours, err := s.UsageHistory(ctx, ref.String(), start.Add(20*time.Minute), true)
	if err != nil || len(hours) != 2 {
		t.Fatalf("%+v, %v", hours, err)
	}
	if !hours[0].At.Equal(start) || !hours[1].At.Equal(start.Add(time.Hour)) || math.Abs(hours[0].CPU.Avg-5.5) > 1e-9 || hours[0].CPU.Max != 11 ||
		math.Abs(hours[1].CPU.Avg-17.5) > 1e-9 || hours[1].CPU.Max != 23 || math.Abs(hours[0].Disk.Avg-5) > 1e-9 || hours[0].Memory != nil {
		t.Errorf("hours: %+v %+v", hours[0].CPU, hours[1].CPU)
	}
	if hours, err = s.UsageHistory(ctx, ref.String(), start.Add(time.Hour), true); err != nil || len(hours) != 1 {
		t.Errorf("since: %+v, %v", hours, err)
	}
	list, err := s.UsageNow(ctx, start)
	if err != nil || len(list) != 2 {
		t.Fatalf("%+v, %v", list, err)
	}
	for _, x := range list {
		if x.Ref == ref && (*x.CPU != 23 || x.MemoryTotal != 8 || x.Name != "a" || x.Disk != nil) { // the disk was not measured the last time
			t.Errorf("last: %+v", x)
		}
	}
	if pts, err := s.UsageHistory(ctx, other.String(), start, false); err != nil || len(pts) != 0 {
		t.Errorf("a machine without any value: %+v, %v", pts, err)
	}
	// Measures of today: every one is kept.
	for i := range 3 {
		v := float64(i)
		if err := s.SaveUsage(ctx, []metrics.Sample{{Ref: other, At: now.Add(time.Duration(i-3) * metrics.Every), CPU: &v, Power: &v, Checked: true, Faults: []core.Fault{{Kind: core.FaultFan, Part: "Fan 1"}}}}); err != nil {
			t.Fatal(err)
		}
	}
	pts, err := s.UsageHistory(ctx, other.String(), now.Add(-2*metrics.Every-time.Minute), false)
	if err != nil || len(pts) != 2 || pts[0].CPU.Avg != 1 || pts[1].CPU.Max != 2 {
		t.Errorf("recent: %+v, %v", pts, err)
	}
}

func TestStops(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" || os.Getenv("CAIRN_TEST_MONGO_DB") != "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set, or a single database allowed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_%d", time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = s.db.Drop(ctx)
		_ = s.Close(ctx)
	}()
	now, memory := time.Now().UTC().Truncate(time.Millisecond), 97.5
	ref := core.SourceRef{System: "pterodactyl", Instance: "eu", ID: "1"}
	off := metrics.Stop{Ref: ref, Kind: core.UsageServer, Name: "survie", Host: "eu-1", From: now.Add(-time.Hour), Seen: now.Add(-55 * time.Minute), Memory: &memory}
	old := metrics.Stop{Ref: ref, From: now.Add(-48 * time.Hour), Seen: now.Add(-47 * time.Hour), Started: now.Add(-47 * time.Hour), Cause: core.StopAsked}
	if err := s.SaveStops(ctx, []metrics.Stop{off, old}); err != nil {
		t.Fatal(err)
	}
	list, err := s.Stops(ctx, now.Add(-24*time.Hour))
	if err != nil || len(list) != 1 || !list[0].Started.IsZero() || list[0].Name != "survie" || *list[0].Memory != memory || !list[0].From.Equal(off.From) {
		t.Fatalf("%+v %v", list, err)
	}
	on := list[0] // as the recorder does: read, completed, saved
	on.Started, on.Cause, on.Tries = now, core.StopUnexpected, 2
	if err := s.SaveStops(ctx, []metrics.Stop{on}); err != nil {
		t.Fatal(err)
	}
	list, err = s.Stops(ctx, now.Add(-metrics.KeepStops))
	if err != nil || len(list) != 2 || !list[0].Started.Equal(now) || list[0].Cause != core.StopUnexpected || list[0].Tries != 2 || list[1].Cause != core.StopAsked {
		t.Fatalf("%+v %v", list, err)
	}
}
