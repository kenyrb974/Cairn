package alert

import (
	"context"
	"errors"
	"testing"
	"time"
)

type notebook struct {
	list []OpenProblem
	fail error
}

func (n *notebook) OpenProblems(context.Context) ([]OpenProblem, error) { return n.list, n.fail }
func (n *notebook) SaveOpenProblems(_ context.Context, l []OpenProblem) error {
	if n.fail == nil {
		n.list = l
	}
	return n.fail
}

// A restart neither repeats a problem nor hides its end.
func TestRestartRemembersWhatWasSent(t *testing.T) {
	ctx, r, mem := context.Background(), &recorder{name: "r"}, &notebook{}
	now := time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC)
	start := func() *Monitor {
		return &Monitor{Notifiers: []Notifier{r}, Repeat: 6 * time.Hour, Now: func() time.Time { return now }, Memory: mem}
	}
	m := start()
	m.Inventory(ctx, inv(true, "eu"))
	if got := r.take(); len(got) != 2 || len(mem.list) != 2 {
		t.Fatalf("first: %+v, kept %+v", got, mem.list)
	}

	now = now.Add(time.Hour)
	m = start()
	m.Inventory(ctx, inv(true, "eu"))
	if got := r.take(); len(got) != 0 {
		t.Errorf("sent again after a restart: %+v", got)
	}
	m.Capacity(ctx, nil, func(string) (bool, bool) { t.Error("asked about another kind"); return true, true })

	// The reminder counts from the message, not from the restart.
	now = now.Add(5 * time.Hour)
	m = start()
	m.Inventory(ctx, inv(true, "eu"))
	if got := r.take(); len(got) != 2 || got[0].Resolved {
		t.Errorf("reminder: %+v", got)
	}

	m = start()
	m.Inventory(ctx, inv(false))
	got := r.take()
	if len(got) != 2 || !got[0].Resolved || !got[1].Resolved || len(mem.list) != 0 {
		t.Errorf("over while Cairn was stopped: %+v, kept %+v", got, mem.list)
	}
}

// Without its memory, Cairn still sends.
func TestAlertsWithoutMemory(t *testing.T) {
	r := &recorder{name: "r"}
	m := &Monitor{Notifiers: []Notifier{r}, Memory: &notebook{fail: errors.New("down")}}
	m.Inventory(context.Background(), inv(true))
	m.Inventory(context.Background(), inv(true))
	if got := r.take(); len(got) != 1 {
		t.Errorf("%+v", got)
	}
}
