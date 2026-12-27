package store

import (
	"testing"
	"time"
)

// What was cut in the middle does not stay under way for ever.
func TestProposalNow(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) *time.Time { at := now.Add(-d); return &at }
	for name, tc := range map[string]struct {
		action   string
		made     time.Duration
		approved *time.Time
		want     string
	}{
		"restart":                    {ProposeRestart, time.Minute, nil, ProposalRunning},
		"restart, cut":               {ProposeRestart, 2 * time.Hour, nil, ProposalFailed},
		"long backup":                {ProposeBackup, 2 * time.Hour, nil, ProposalRunning},
		"backup, cut":                {ProposeBackup, 13 * time.Hour, nil, ProposalUnknown},
		"backup approved days later": {ProposeBackup, 72 * time.Hour, ago(time.Hour), ProposalRunning},
	} {
		p := Proposal{Action: tc.action, State: ProposalRunning, CreatedAt: now.Add(-tc.made), ExpiresAt: now.Add(time.Hour), DecidedAt: tc.approved}
		if got := p.Now(now); got != tc.want {
			t.Errorf("%s: %s, want %s", name, got, tc.want)
		}
	}
}
