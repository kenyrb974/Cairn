package action

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

type fakePlace struct {
	core.Place
	st    core.PlaceState
	err   error
	calls int
}

func (p *fakePlace) State(context.Context) (core.PlaceState, error) { return p.st, nil }
func (p *fakePlace) HasSnapshot(_ context.Context, id string) (bool, error) {
	return id == "here", nil
}
func (p *fakePlace) Snapshot(context.Context, string) (string, error) {
	p.calls++
	return "new", p.err
}
func (p *fakePlace) RestoreSnapshot(context.Context, string) error { p.calls++; return p.err }

type lockPlace struct {
	fakePlace
	locked bool
}

func (p *lockPlace) SetSnapshotLock(_ context.Context, _ string, locked bool) error {
	p.calls++
	p.locked = locked
	return p.err
}

func TestLock(t *testing.T) {
	mem, p := memory.New(), &lockPlace{}
	r := BackupRunner{Runner: *runner(mem), Server: "pterodactyl:eu:5", Place: p}
	if err := r.Lock(t.Context(), "elsewhere", true); !errors.Is(err, ErrNoBackup) || p.calls != 0 {
		t.Errorf("of another server: %v", err)
	}
	if err := r.Lock(t.Context(), "here", true); err != nil || !p.locked {
		t.Errorf("protected: %v", err)
	}
	if err := r.Lock(t.Context(), "here", false); err != nil || p.locked {
		t.Errorf("open: %v", err)
	}
	r.Place = &fakePlace{}
	if err := r.Lock(t.Context(), "here", true); !errors.Is(err, ErrNotCapable) {
		t.Errorf("a system without locks: %v", err)
	}
	ev, _ := mem.ListAudit(t.Context(), store.AuditFilter{})
	if len(ev) != 4 || ev[0].Action != string(UnlockBackup) || ev[2].Action != string(LockBackup) {
		t.Errorf("audit: %+v", ev)
	}
}

func TestBackups(t *testing.T) {
	ok := core.PlaceState{Power: "running", Snapshots: 1}
	refusal := &httpx.StatusError{Code: 400}
	for name, c := range map[string]struct {
		st    core.PlaceState
		id    string // "" to make one
		err   error
		want  error
		calls int
		step  store.AuditStep // "" for no trace
	}{
		"made":           {ok, "", nil, nil, 1, store.StepDone},
		"no room":        {core.PlaceState{}, "", nil, ErrFull, 0, ""},
		"suspended":      {core.PlaceState{Busy: true}, "here", nil, ErrBusyServer, 0, ""},
		"unknown backup": {ok, "elsewhere", nil, ErrNoBackup, 0, ""},
		"restored":       {ok, "here", nil, nil, 1, store.StepDone},
		"refused":        {ok, "here", refusal, refusal, 1, store.StepFailed},
		"failed there":   {ok, "here", fmt.Errorf("x: %w", core.ErrFailedThere), core.ErrFailedThere, 1, store.StepFailed},
		// The panel answers 4xx once the work began: it is not a refusal.
		"lost on the way": {ok, "here", fmt.Errorf("%w: %w", core.ErrAccepted, refusal), ErrUnknownOutcome, 1, store.StepUnknown},
		"not said":        {ok, "here", fmt.Errorf("%w: %w", core.ErrUnconfirmed, refusal), ErrUnknownOutcome, 1, store.StepUnknown},
		"answer lost":     {ok, "", errors.New("reset"), ErrUnknownOutcome, 1, store.StepUnknown},
	} {
		mem, p := memory.New(), &fakePlace{st: c.st, err: c.err}
		r := BackupRunner{Runner: *runner(mem), Server: "pterodactyl:eu:5", Place: p}
		var err error
		if up := false; c.id == "" {
			_, err = r.Make(t.Context(), "n")
		} else if up, err = r.Restore(t.Context(), c.id); err == nil && !up {
			t.Errorf("%s: it was running", name)
		}
		if !errors.Is(err, c.want) || p.calls != c.calls {
			t.Errorf("%s: %v, %d calls", name, err, p.calls)
		}
		ev, _ := mem.ListAudit(t.Context(), store.AuditFilter{})
		if c.step == "" && len(ev) != 0 || c.step != "" && (len(ev) != 2 || ev[0].Step != c.step) {
			t.Errorf("%s: %+v", name, ev)
		}
		if _, err := r.Link(t.Context(), "here"); !errors.Is(err, ErrNotCapable) {
			t.Errorf("a panel without links: %v", err)
		}
	}
}
