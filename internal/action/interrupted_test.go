package action

import (
	"context"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

func TestCloseInterrupted(t *testing.T) {
	ctx, st, now := context.Background(), memory.New(), time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	add := func(ago time.Duration, op, act string, step store.AuditStep) {
		st.AppendAudit(ctx, store.AuditEvent{Time: now.Add(-ago), Actor: "keny", Action: act, Target: "clientxcms:main:" + op, OpID: op, Step: step})
	}
	add(time.Hour, "1", "suspend", store.StepIntent)
	add(time.Hour, "1", "suspend", store.StepDone)
	add(time.Hour, "2", "suspend", store.StepIntent) // cut
	add(time.Hour, "3", "overdue.run", store.StepIntent)
	add(time.Minute, "5", "suspend", store.StepIntent)     // maybe under way elsewhere
	add(90*24*time.Hour, "4", "suspend", store.StepIntent) // too old to matter
	open, err := CloseInterrupted(ctx, st, now)
	if err != nil || len(open) != 1 || open[0].OpID != "2" {
		t.Fatalf("%+v %v", open, err)
	}
	ev, _ := st.ListAudit(ctx, store.AuditFilter{Target: "clientxcms:main:2"})
	if len(ev) != 2 || ev[0].Step != store.StepUnknown {
		t.Fatalf("audit = %+v", ev)
	}
	if again, _ := CloseInterrupted(ctx, st, now.Add(StillGoing)); len(again) != 1 || again[0].OpID != "5" {
		t.Fatalf("second look: %+v", again)
	}
}
