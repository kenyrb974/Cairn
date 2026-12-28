package mongostore

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/kenyrb974/cairn/internal/status"
)

// Like TestMongoStore: skipped unless CAIRN_TEST_MONGO_URI is set. The
// account must be allowed to write to a database named cairn_test_*.
func TestMongoStatus(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" || os.Getenv("CAIRN_TEST_MONGO_DB") != "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set, or a single database allowed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_status_%d", time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		names, _ := s.db.ListCollectionNames(ctx, bson.D{})
		for _, n := range names {
			_ = s.db.Collection(n).Drop(ctx)
		}
		_ = s.Close(ctx)
	}()
	now := time.Now().UTC().Truncate(time.Millisecond)

	// Status page: default, components replaced, notices closed once,
	// periods only move forward.
	if p, err := s.StatusPage(ctx); err != nil || p.Public || p.Title != status.DefaultTitle {
		t.Fatalf("default page: %+v %v", p, err)
	}
	for _, title := range []string{"A", "B"} {
		if err := s.SaveStatusPage(ctx, status.Page{Title: title, Public: true}); err != nil {
			t.Fatal(err)
		}
	}
	if p, _ := s.StatusPage(ctx); p.Title != "B" || !p.Public {
		t.Fatalf("page: %+v", p)
	}
	comp := status.Component{ID: "c", Name: "Panel", Target: "manual", CreatedAt: now}
	for _, name := range []string{"Panel", "Panel 2"} {
		comp.Name = name
		if err := s.SaveStatusComponent(ctx, comp); err != nil {
			t.Fatal(err)
		}
	}
	if l, err := s.StatusComponents(ctx); err != nil || len(l) != 1 || l[0].Name != "Panel 2" || l[0].RemovedAt != nil {
		t.Fatalf("components: %+v %v", l, err)
	}
	n := status.Notice{ID: "n", Kind: status.KindIncident, Title: "t", Body: "b", Components: []string{"c"}, Impact: status.Down, Stage: status.Investigating, StartsAt: now, CreatedAt: now}
	if err := s.InsertNotice(ctx, n); err != nil {
		t.Fatal(err)
	}
	for _, stage := range []status.Stage{status.Identified, status.Resolved} {
		c, err := n.Follow(status.Update{At: now.Add(time.Minute), By: "t", Stage: stage, Body: "x"}, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.ChangeNotice(ctx, "n", c); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.ChangeNotice(ctx, "n", status.NoticeChange{Update: status.Update{Body: "late"}}); err != status.ErrClosed {
		t.Fatalf("change after the end: %v", err)
	}
	if l, err := s.Notices(ctx); err != nil || len(l) != 1 || len(l[0].Updates) != 2 || l[0].Stage != status.Resolved || l[0].ClosedAt == nil || l[0].EndsAt != nil {
		t.Fatalf("notices: %+v %v", l, err)
	}
	if p, err := s.LastPeriod(ctx, "c"); err != nil || p != nil {
		t.Fatalf("no period yet: %+v %v", p, err)
	}
	start := time.Now().UTC().Truncate(time.Second)
	for i, st := range []status.State{status.Operational, status.Operational, status.Down, status.Down, status.Down} {
		at := start.Add(time.Duration(min(i, 3)) * time.Minute) // the last one is a repeat
		if err := status.Record(ctx, s, map[string]status.State{"c": st}, at); err != nil {
			t.Fatal(err)
		}
	}
	ps, err := s.Periods(ctx, start.Add(-time.Hour))
	if err != nil || len(ps) != 2 {
		t.Fatalf("periods: %+v %v", ps, err)
	}
	if last, _ := s.LastPeriod(ctx, "c"); last.State != status.Down || last.To.Sub(last.From) != time.Minute {
		t.Fatalf("last period: %+v", last)
	}

	day, hour := status.HourOf(start)
	for range 2 {
		if err := s.AddTimes(ctx, map[string]time.Duration{"check:a": 30 * time.Millisecond, "check:b": time.Second}, start); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddTimes(ctx, nil, start); err != nil {
		t.Fatal(err)
	}
	if err := s.AddTimes(ctx, map[string]time.Duration{"check:a": time.Second}, start.AddDate(0, 0, -3)); err != nil {
		t.Fatal(err)
	}
	ts, err := s.Times(ctx, start.Add(-time.Hour))
	if err != nil || len(ts) < 2 {
		t.Fatalf("times: %+v %v", ts, err)
	}
	for _, x := range ts {
		if x.Component == "check:a" && x.Day.Equal(day) && x.Hours[hour] != (status.Took{Count: 2, Micros: 60_000}) {
			t.Errorf("times of check:a: %+v", x)
		}
		if x.Day.Before(day.AddDate(0, 0, -1)) {
			t.Errorf("too old: %+v", x)
		}
	}
}
