package growth

import (
	"testing"
	"time"
)

func TestBuildChurn(t *testing.T) {
	marks := []Mark{
		mark("2026-07", "a:x", "1@2025-01-05", "2@2026-07-02", "3"),
		mark("2026-08", "a:x", "1", "2", "4@2026-08-03", "5@2026-08-20"),
		mark("2026-09", "a:x", "1", "4"),
		// October: not read.
		mark("2026-11", "a:x", "4", "6@2026-11-02"),
		mark("2026-12", "a:x", "4"),
		mark("2026-12", "b:y", "1"),
	}
	c := BuildChurn(marks, Options{Now: day("2026-12-15"), Loc: time.UTC, Months: 12})
	got := ""
	for _, s := range c.Stops {
		got += s.Month.Format("01") + ":" + s.ID + " "
	}
	if got != "12:6 11:1 09:2 09:5 08:3 " {
		t.Errorf("stops = %s", got)
	}
	if c.Dated != 4 || c.Bands[0].Count != 2 || c.Bands[1].Count != 1 || c.Bands[4].Count != 1 {
		t.Errorf("bands = %+v (%d dated)", c.Bands, c.Dated)
	}
	// November, August, July; not January 2025, which began before the marks.
	if len(c.Cohorts) != 3 || c.Cohorts[1].Size != 2 {
		t.Fatalf("cohorts = %+v", c.Cohorts)
	}
	aug := c.Cohorts[1]
	if aug.Pct(0) != 50 || aug.Pct(1) != 50 || aug.Pct(2) != -1 {
		t.Errorf("august = %+v", aug)
	}
	if nov := c.Cohorts[0]; nov.Pct(0) != -1 {
		t.Errorf("december is not over: %+v", nov)
	}
	if short := BuildChurn(marks, Options{Now: day("2026-12-15"), Loc: time.UTC, Months: 2}); len(short.Stops) != 2 {
		t.Errorf("two months: %+v", short.Stops)
	}
}
