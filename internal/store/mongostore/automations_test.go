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
