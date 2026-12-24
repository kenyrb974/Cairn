package status

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestUndeclared(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	ago := func(min int) time.Time { return now.Add(-time.Duration(min) * time.Minute) }
	comps := []Component{{ID: "a", Target: "source:x"}, {ID: "b", Target: "source:y"}, {ID: "m", Target: TargetManual}}
	periods := []Period{
		{"a", Down, ago(600), ago(570)}, {"b", Down, ago(590), ago(560)}, // one outage on two components
		{"a", Down, ago(300), ago(298)}, // too short
		{"m", Down, ago(300), ago(200)}, // declared by nature
		{"a", Down, ago(100), ago(50)},  // told
		{"b", Down, ago(20), ago(0)},    // still there
	}
	end := ago(60)
	told := []Notice{{Kind: KindIncident, Components: []string{"a"}, StartsAt: ago(90), ClosedAt: &end}}
	got := Undeclared(periods, comps, told, ago(1000), now, 5*time.Minute)
	if len(got) != 2 || !got[0].Ongoing || got[1].Ongoing || !slices.Equal(got[1].Components, []string{"a", "b"}) || !got[1].To.Equal(ago(560)) {
		t.Fatalf("outages: %+v", got)
	}
}

func TestStateChanges(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	ago := func(min int) time.Time { return now.Add(-time.Duration(min) * time.Minute) }
	periods := []Period{{"a", Operational, ago(500), ago(100)}, {"a", Down, ago(100), ago(80)}, {"a", Operational, ago(80), ago(60)}, {"a", Operational, ago(30), ago(0)}, {"z", Down, ago(90), ago(0)}}
	var states []State
	for _, c := range StateChanges(periods, []string{"a"}, ago(200), now, now) {
		states = append(states, c.State)
	}
	// Down, back, then Cairn stopped for half an hour.
	if !slices.Equal(states, []State{Down, Operational, Unknown, Operational}) {
		t.Errorf("states: %v", states)
	}
}

func TestIncidentFile(t *testing.T) {
	ctx, st, at := context.Background(), &MemoryStatus{}, time.Now()
	note := func(body string) error {
		return EditFile(ctx, st, "i", func(f *IncidentFile) error { return f.AddNote(Note{At: at, By: "a", Body: body}) })
	}
	if err := errors.Join(note("un"), note("deux")); err != nil {
		t.Fatal(err)
	}
	if note("") == nil {
		t.Error("empty note accepted")
	}
	f, _ := st.IncidentFile(ctx, "i")
	if len(f.Notes) != 2 || f.Version != 2 {
		t.Fatalf("file: %+v", f)
	}
	stale := f
	if err := note("trois"); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveIncidentFile(ctx, stale); !errors.Is(err, ErrFileChanged) {
		t.Errorf("stale review saved: %v", err)
	}
	if f.AddAction(FollowUp{ID: "x", Text: "Changer le disque"}) != nil || f.SetAction("x", true, "b", at) != nil || f.Actions[0].DoneBy != "b" || f.SetAction("y", true, "b", at) == nil {
		t.Errorf("actions: %+v", f.Actions)
	}
	if (Review{DoneAt: &at}).Validate() == nil || (Review{DoneAt: &at, Cause: "c"}).Validate() != nil {
		t.Error("a finished review needs a cause")
	}
}
