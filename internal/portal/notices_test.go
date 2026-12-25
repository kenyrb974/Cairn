package portal

import (
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// A service can be suspended by hand long before its due date: that date is
// not when it happened, and must not be shown as such.
func TestSuspendedNoticeDate(t *testing.T) {
	now := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	rights := tenant.Rights{Owner: true}
	for name, c := range map[string]struct{ due, want time.Time }{
		"late payment": {now.AddDate(0, 0, -3), now.AddDate(0, 0, -3)},
		"by hand":      {now.AddDate(0, 1, 0), time.Time{}},
		"no due date":  {time.Time{}, time.Time{}},
	} {
		got := serviceNotices([]tenant.Service{{ID: "a", Name: "web", Status: core.StatusSuspended, Due: c.due}}, rights, now)
		if len(got) != 1 || !got[0].At.Equal(c.want) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
