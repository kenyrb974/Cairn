package action

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
)

// interruptedWindow is how far back CloseInterrupted looks.
const interruptedWindow = 30 * 24 * time.Hour

// StillGoing is how long an action may last: one that began since may be under
// way in another Cairn or on the command line.
const StillGoing = 10 * time.Minute

// CloseInterrupted finds the actions whose intent was written but not
// their result (power cut, kill -9), and writes in the audit log that
// their outcome is unknown. Call it when Cairn starts, and once more after
// StillGoing: the most recent are left for then. It changes nothing
// on the sources and returns the actions to check by hand, oldest first.
func CloseInterrupted(ctx context.Context, st store.Store, now time.Time) ([]store.AuditEvent, error) {
	events, err := st.ListAudit(ctx, store.AuditFilter{Since: now.Add(-interruptedWindow)})
	if err != nil {
		return nil, err
	}
	key := func(e store.AuditEvent) string { return e.OpID + "|" + e.Action + "|" + e.Target }
	ended := map[string]bool{}
	for _, e := range events {
		if e.Step != store.StepIntent {
			ended[key(e)] = true
		}
	}
	var open []store.AuditEvent
	for _, e := range events {
		// An overdue run only groups suspensions, which have their own entries.
		if e.Step == store.StepIntent && !ended[key(e)] && e.Action != "overdue.run" && now.Sub(e.Time) >= StillGoing {
			open = append(open, e)
		}
	}
	slices.Reverse(open)
	for _, e := range open {
		if err := st.AppendAudit(ctx, store.AuditEvent{Time: now.UTC(), Actor: "cairn", Action: e.Action, Target: e.Target,
			Step: store.StepUnknown, OpID: e.OpID, Detail: fmt.Sprintf("Cairn stopped before the result of the action of %s by %s was written", e.Time.UTC().Format(time.RFC3339), e.Actor),
		}); err != nil {
			return open, err
		}
	}
	return open, nil
}
