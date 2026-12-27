package mongostore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/automate"
	"github.com/kenyrb974/cairn/internal/store"
)

// Like TestMongoStore: skipped unless CAIRN_TEST_MONGO_URI is set.
func TestAutomations(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" || os.Getenv("CAIRN_TEST_MONGO_DB") != "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set, or a single database allowed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_automations_%d", time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = s.db.Drop(context.WithoutCancel(ctx))
		_ = s.Close(ctx)
	}()
	r := automate.Rule{ID: "a", Name: "RAM", Trigger: "machine_memory", Mode: automate.On, Threshold: 90.5, Days: []int{1, 2}, Channels: []string{"mail"}}
	if err := s.SaveAutomationRule(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveAutomationRule(ctx, r); !errors.Is(err, store.ErrSettingChanged) {
		t.Errorf("created twice: %v", err)
	}
	r.Version, r.Threshold = 1, 80
	if err := s.SaveAutomationRule(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveAutomationRule(ctx, r); !errors.Is(err, store.ErrSettingChanged) {
		t.Errorf("old version: %v", err)
	}
	list, err := s.AutomationRules(ctx)
	if err != nil || len(list) != 1 || list[0].Version != 2 || list[0].Threshold != 80 || !slices.Equal(list[0].Days, r.Days) {
		t.Fatalf("%+v %v", list, err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	m := automate.Memory{Rule: "a", Key: "k", Watches: []automate.Watched{{Ref: "proxmox:pve:n1.example", Watch: automate.Watch{Name: "n1", Since: now, Last: now}}}}
	for range 2 {
		if err := s.SaveAutomationMemory(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.AutomationMemory(ctx)
	if err != nil || len(got) != 1 || len(got[0].Watches) != 1 || got[0].Watches[0].Name != "n1" || !got[0].Watches[0].Since.Equal(now) || !got[0].Watches[0].Told.IsZero() {
		t.Fatalf("%+v %v", got, err)
	}
	for i, st := range []automate.Status{automate.Pending, automate.Sent, automate.Pending} {
		run := automate.Run{ID: string(rune('x' + i)), Rule: "a", At: now.Add(time.Duration(i) * time.Second), Lines: []string{"n1"}, Status: st}
		if err := s.SaveAutomationRun(ctx, run); err != nil {
			t.Fatal(err)
		}
	}
	s.SaveAutomationRun(ctx, automate.Run{ID: "z", Rule: "a", At: now.Add(2 * time.Second), Status: automate.Sent})
	if runs, err := s.AutomationRuns(ctx, "a", "", 2); err != nil || len(runs) != 2 || runs[0].ID != "z" || runs[0].Status != automate.Sent {
		t.Errorf("%+v %v", runs, err)
	}
	if runs, _ := s.AutomationRuns(ctx, "", automate.Pending, 10); len(runs) != 1 || runs[0].ID != "x" {
		t.Errorf("pending %+v", runs)
	}
	end := now.Add(time.Minute)
	f := automate.Flow{ID: "f1", Rule: "a", At: now, State: automate.FlowRunning, Due: now, Steps: []automate.FlowStep{{Step: automate.Step{Do: automate.DoRestart, Target: "p:eu:1.x", Auto: true}, State: automate.StepRunning, Order: "o", At: &now, End: &end}, {Step: automate.Step{Do: automate.DoWait, Minutes: 5}}}}
	if err := s.SaveAutomationFlow(ctx, f); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveAutomationFlow(ctx, f); !errors.Is(err, store.ErrConflict) {
		t.Errorf("flow created twice: %v", err)
	}
	if err := s.SaveAutomationFlow(ctx, automate.Flow{ID: "f0", Rule: "b", At: now.Add(-time.Hour), State: automate.FlowDone}); err != nil {
		t.Fatal(err)
	}
	if l, err := s.AutomationFlows(ctx, "", "", time.Time{}, 10); err != nil || len(l) != 2 || l[0].ID != "f1" || l[0].Steps[0].Target != "p:eu:1.x" || !l[0].Steps[0].End.Equal(end) || l[0].Steps[1].Minutes != 5 {
		t.Fatalf("%+v %v", l, err)
	}
	if l, _ := s.AutomationFlows(ctx, "b", automate.FlowDone, now.Add(-time.Minute), 10); len(l) != 0 {
		t.Errorf("since: %+v", l)
	}
	f.Version, f.State = 1, automate.FlowDone
	if err := s.SaveAutomationFlow(ctx, f); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveAutomationFlow(ctx, f); !errors.Is(err, store.ErrConflict) {
		t.Errorf("old version: %v", err)
	}
	if x, err := s.AutomationFlow(ctx, "f1"); err != nil || x.State != automate.FlowDone || x.Version != 2 {
		t.Errorf("%+v %v", x, err)
	}
	if _, err := s.AutomationFlow(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown flow: %v", err)
	}
	// After a restore, nothing acts by itself.
	auto := automate.Rule{ID: "auto", Name: "Seule", Mode: automate.On, Then: []automate.Step{{Do: automate.DoRestart, Auto: true}}}
	if err := s.SaveAutomationRule(ctx, auto); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveAutomationFlow(ctx, automate.Flow{ID: "f2", Rule: "auto", At: now, State: automate.FlowRunning}); err != nil {
		t.Fatal(err)
	}
	if calmed, stopped, err := automate.Calm(ctx, s, "restore", now); err != nil || calmed != 1 || stopped != 1 {
		t.Errorf("calm: %d %d %v", calmed, stopped, err)
	}
	if l, _ := s.AutomationRules(ctx); len(l) != 2 || l[0].Mode != automate.On || l[1].Mode != automate.Observe {
		t.Errorf("rules %+v", l)
	}
	if err := s.DeleteAutomationRule(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.AutomationMemory(ctx); len(got) != 0 {
		t.Error("memory kept")
	}
	if err := s.DeleteAutomationRule(ctx, "a"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("twice: %v", err)
	}
}
