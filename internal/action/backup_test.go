package action

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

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

type prunePlace struct {
	fakePlace
	list    []core.Snapshot
	deleted []string
	refuse  error
}

func (p *prunePlace) Snapshots(context.Context) ([]core.Snapshot, error) {
	return slices.Clone(p.list), nil
}
func (p *prunePlace) Snapshot(context.Context, string) (string, error) {
	if p.err != nil {
		return "", p.err
	}
	p.list = append(p.list, core.Snapshot{ID: "new", At: time.Unix(1000, 0), Good: true})
	return "new", nil
}
func (p *prunePlace) DeleteSnapshot(_ context.Context, id string) error {
	if p.refuse != nil {
		return p.refuse
	}
	p.deleted = append(p.deleted, id)
	p.list = slices.DeleteFunc(p.list, func(s core.Snapshot) bool { return s.ID == id })
	return nil
}

func TestRotate(t *testing.T) {
	at := func(id string, sec int64, flags string) core.Snapshot {
		return core.Snapshot{ID: id, At: time.Unix(sec, 0), Good: !strings.Contains(flags, "bad"), Locked: strings.Contains(flags, "locked")}
	}
	now := time.Now().Unix()
	mine := []string{"m1", "m2", "m3", "gone"}
	for name, c := range map[string]struct {
		list    []core.Snapshot
		room    int
		keep    int
		err     error // of the new one
		refuse  error
		want    error
		deleted string
		left    bool
	}{
		"nothing to delete":            {[]core.Snapshot{at("m1", 1, "")}, 1, 2, nil, nil, nil, "", false},
		"the oldest of mine":           {[]core.Snapshot{at("m2", 2, ""), at("m1", 1, ""), at("m3", 3, "")}, 1, 2, nil, nil, nil, "m1 m2", false},
		"never someone else's":         {[]core.Snapshot{at("client", 1, ""), at("m1", 2, "")}, 1, 1, nil, nil, nil, "m1", false},
		"never a protected one":        {[]core.Snapshot{at("m1", 1, "locked"), at("m2", 2, "")}, 1, 1, nil, nil, nil, "m2", false},
		"asked to delete nothing":      {[]core.Snapshot{at("m1", 1, ""), at("m2", 2, "")}, 1, 0, nil, nil, nil, "", false},
		"full":                         {[]core.Snapshot{at("m1", 1, ""), at("m2", 2, "")}, 0, 2, nil, nil, nil, "m1", false},
		"full of someone else's":       {[]core.Snapshot{at("client", 1, ""), at("m1", 2, "")}, 0, 2, nil, nil, ErrFull, "", false},
		"full, only the last good one": {[]core.Snapshot{at("m1", 1, "")}, 0, 1, nil, nil, ErrFull, "", false},
		"full, the newer one is bad":   {[]core.Snapshot{at("m1", 1, ""), at("m2", 2, "bad")}, 0, 1, nil, nil, ErrFull, "", false},
		"full, protected":              {[]core.Snapshot{at("m1", 1, "locked"), at("m2", 2, "locked")}, 0, 1, nil, nil, ErrFull, "", false},
		"full, two just made":          {[]core.Snapshot{at("m1", 1, ""), at("m2", 2, ""), at("client", now, ""), at("client2", now, "")}, 0, 2, nil, nil, ErrTooSoon, "", false},
		"full, one just made":          {[]core.Snapshot{at("m1", 1, ""), at("m2", 2, ""), at("client", now, "")}, 0, 2, nil, nil, nil, "m1", false},
		"the new one fails":            {[]core.Snapshot{at("m1", 1, ""), at("m2", 2, "")}, 1, 1, core.ErrFailedThere, nil, core.ErrFailedThere, "", false},
		"the panel refuses to delete":  {[]core.Snapshot{at("m1", 1, ""), at("m2", 2, "")}, 1, 1, nil, &httpx.StatusError{Code: 400}, nil, "", true},
	} {
		mem := memory.New()
		p := &prunePlace{fakePlace: fakePlace{st: core.PlaceState{Snapshots: c.room}, err: c.err}, list: c.list, refuse: c.refuse}
		r := BackupRunner{Runner: *runner(mem), Server: "pterodactyl:eu:5", Place: p}
		id, gone, left, err := r.Rotate(t.Context(), "n", mine, c.keep)
		if !errors.Is(err, c.want) || (err == nil) != (id == "new") || strings.Join(p.deleted, " ") != c.deleted || gone != len(p.deleted) || (left != nil) != c.left {
			t.Errorf("%s: %q, %d gone %v, %v, %v", name, id, gone, p.deleted, left, err)
		}
		ev, _ := mem.ListAudit(t.Context(), store.AuditFilter{})
		n := 0
		for _, e := range ev {
			if e.Action == string(DeleteBackup) && e.Step == store.StepDone {
				n++
			}
		}
		if n != gone {
			t.Errorf("%s: %d deletions in the audit log", name, n)
		}
	}
	r := BackupRunner{Runner: *runner(memory.New()), Server: "s", Place: &fakePlace{st: core.PlaceState{Snapshots: 1}}}
	if id, gone, left, err := r.Rotate(t.Context(), "n", mine, 1); id != "new" || gone != 0 || !errors.Is(left, ErrNotCapable) || err != nil {
		t.Errorf("a system that cannot delete: %q %d %v %v", id, gone, left, err)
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
		"too often":      {ok, "", &httpx.StatusError{Code: 429}, ErrTooSoon, 1, store.StepFailed},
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
