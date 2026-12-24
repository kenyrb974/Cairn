package tasks

import (
	"context"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// A task that panics is a failed run in the audit log, not the end of Cairn.
func TestPanickingTaskIsAFailedRun(t *testing.T) {
	st := memory.New()
	s := &Scheduler{Store: st, Tasks: []Task{{Name: "broken", Schedule: every{time.Hour}, Run: func(context.Context) (string, error) { panic("boom") }}}}
	if _, err := s.RunNow(context.Background(), "broken"); err == nil {
		t.Fatal("no error")
	}
	ev, _ := st.ListAudit(context.Background(), store.AuditFilter{})
	if len(ev) != 1 || ev[0].Step != store.StepFailed {
		t.Fatalf("audit = %+v", ev)
	}
}
