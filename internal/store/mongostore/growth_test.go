package mongostore

import (
	"context"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/growth"
)

func testGrowth(t *testing.T, ctx context.Context, s *Store) {
	t.Helper()
	since := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, m := range []growth.Mark{
		{Month: "2026-12", Source: "a:x", TakenAt: since, Customers: []growth.Item{{ID: "1"}}},
		{Month: "2026-11", Source: "a:x", TakenAt: since},
		{Month: "2026-12", Source: "a:x", TakenAt: since, Customers: []growth.Item{{ID: "1"}, {ID: "2", Since: since}}},
	} {
		if err := s.SaveGrowthMark(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.GrowthMarks(ctx)
	if err != nil || len(got) != 2 || got[0].Month != "2026-11" || len(got[1].Customers) != 2 {
		t.Fatalf("growth marks = %+v, %v", got, err)
	}
	if c := got[1].Customers; !c[0].Since.IsZero() || !c[1].Since.Equal(since) {
		t.Errorf("dates = %+v", c)
	}
}
