package action

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// powerPanel answers the states in turn, then the last one for ever.
type powerPanel struct {
	fakePanel
	states   []core.PowerState
	reads    int
	restarts int
	err      error
}

func (p *powerPanel) PowerState(context.Context, core.Server) (core.PowerState, error) {
	st := p.states[min(p.reads, len(p.states)-1)]
	p.reads++
	return st, nil
}
func (p *powerPanel) Restart(context.Context, core.Server) error { p.restarts++; return p.err }

func TestRestart(t *testing.T) {
	st := func(s string, up time.Duration) core.PowerState { return core.PowerState{State: s, Uptime: up} }
	old := st("running", time.Hour)
	cut := errors.New("connection reset")
	for name, c := range map[string]struct {
		states  []core.PowerState
		sendErr error
		want    error
		step    store.AuditStep
	}{
		"old answer kept, stops, starts":     {[]core.PowerState{old, old, st("stopping", time.Hour), st("offline", 0), st("starting", time.Second)}, nil, nil, store.StepDone},
		"no uptimes, the answer says it":     {[]core.PowerState{{State: "running", NoUptime: true}}, nil, nil, store.StepDone},
		"no uptimes, answer lost, not seen":  {[]core.PowerState{{State: "running", NoUptime: true}}, cut, ErrUnknownOutcome, store.StepUnknown},
		"no uptimes, answer lost, stop seen": {[]core.PowerState{{State: "running", NoUptime: true}, {State: "offline", NoUptime: true}, {State: "running", NoUptime: true}}, cut, nil, store.StepDone},
		"already running again":              {[]core.PowerState{old, st("running", time.Second)}, nil, nil, store.StepDone},
		"was off":                            {[]core.PowerState{st("offline", 0), st("offline", 0), st("running", 0)}, nil, nil, store.StepDone},
		"never comes back":                   {[]core.PowerState{old, st("offline", 0)}, nil, ErrDown, store.StepUnknown},
		"crashes just after":                 {[]core.PowerState{old, st("starting", time.Second), st("running", 2*time.Second), st("offline", 0)}, nil, ErrStopped, store.StepUnknown},
		"nothing changes":                    {[]core.PowerState{old, st("running", time.Hour+time.Second)}, nil, ErrNotSeen, store.StepUnknown},
		"answer lost, restarted":             {[]core.PowerState{old, st("running", time.Second)}, cut, nil, store.StepDone},
		"answer lost, not seen":              {[]core.PowerState{old}, cut, ErrUnknownOutcome, store.StepUnknown},
		"refused, no wait for a new process": {[]core.PowerState{old, st("running", 0)}, &httpx.StatusError{Code: 409}, &httpx.StatusError{Code: 409}, store.StepFailed},
	} {
		// On a clock of its own: a real one ticks every 15 ms on Windows.
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				inv, _, _, _ := setup(core.LinkExternalID)
				p := &powerPanel{states: c.states, err: c.sendErr}
				plan, err := NewRestart(context.Background(), inv, "pterodactyl:eu:5", func(string) (any, bool) { return p, true })
				if err != nil {
					t.Fatal(err)
				}
				mem := memory.New()
				r := &RestartRunner{Runner: *runner(mem, "5"), Watch: 40 * time.Millisecond, Every: time.Millisecond, Settle: 20 * time.Millisecond}
				err = r.Run(context.Background(), plan)
				var se *httpx.StatusError
				if !errors.Is(err, c.want) && !(errors.As(c.want, &se) && errors.As(err, &se)) {
					t.Errorf("err = %v, want %v", err, c.want)
				}
				ev, _ := mem.ListAudit(context.Background(), store.AuditFilter{})
				if p.restarts != 1 || len(ev) != 2 || ev[0].Step != c.step || ev[1].Step != store.StepIntent {
					t.Errorf("restarts %d, audit %+v", p.restarts, ev)
				}
			})
		})
	}
}

func TestNoRestartDuringInstall(t *testing.T) {
	inv, _, _, _ := setup(core.LinkExternalID)
	p := &powerPanel{states: []core.PowerState{{State: "installing", NoUptime: true}}}
	if _, err := NewRestart(t.Context(), inv, "pterodactyl:eu:5", func(string) (any, bool) { return p, true }); !errors.Is(err, ErrInstalling) {
		t.Error(err)
	}
}

func TestRestartDoesNothingWithout(t *testing.T) {
	inv, _, _, _ := setup(core.LinkExternalID)
	p := &powerPanel{states: []core.PowerState{{State: "running", Uptime: time.Hour}}}
	res := func(string) (any, bool) { return p, true }
	ctx := context.Background()
	plan, _ := NewRestart(ctx, inv, "pterodactyl:eu:5", res)
	for name, r := range map[string]*Runner{"confirmation": runner(memory.New(), "6"), "audit log": runner(&brokenStore{memory.New()}, "5")} {
		if err := (&RestartRunner{Runner: *r}).Run(ctx, plan); err == nil || p.restarts != 0 {
			t.Errorf("without %s: err %v, restarts %d", name, err, p.restarts)
		}
	}
	p.suspended = true
	if _, err := NewRestart(ctx, inv, "pterodactyl:eu:5", res); !errors.Is(err, ErrSuspended) {
		t.Errorf("suspended: %v", err)
	}
	if _, err := NewRestart(ctx, inv, "pterodactyl:eu:9", res); !errors.Is(err, ErrNoServer) {
		t.Errorf("unknown: %v", err)
	}
	if _, err := NewRestart(ctx, inv, "pterodactyl:eu:5", func(string) (any, bool) { return &fakePanel{}, true }); !errors.Is(err, ErrNotCapable) {
		t.Errorf("not capable: %v", err)
	}
}

// A source may bear the id of an extension: its panel must not receive an
// order meant for a server the extension brought. A suspension never goes to one.
func TestExtensionServersGetNoOrder(t *testing.T) {
	inv, _, _, _ := setup(core.LinkMapping)
	inv.Servers[0].Ref.System = core.SystemExtension
	inv.Links[0].Server = inv.Servers[0].Ref
	p := &powerPanel{states: []core.PowerState{{State: "running"}}}
	ref := inv.Servers[0].Ref
	byName := func(name string) (any, bool) { return p, name == ref.Instance }
	if _, err := NewRestart(context.Background(), inv, ref.String(), byName); !errors.Is(err, ErrNotCapable) {
		t.Errorf("restart: %v", err)
	}
	if _, err := NewRestart(context.Background(), inv, ref.String(), func(name string) (any, bool) { return p, name == "extension:"+ref.Instance }); err != nil {
		t.Errorf("restart by the extension: %v", err)
	}
	if _, err := NewPlan(inv, Suspend, "clientxcms:main:1234", func(string) (any, bool) { return p, true }); !errors.Is(err, ErrNotCapable) {
		t.Errorf("suspension: %v", err)
	}
}
