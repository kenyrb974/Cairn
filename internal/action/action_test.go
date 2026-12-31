package action

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/internal/turn"
)

type fakeBilling struct {
	status    core.ServiceStatus
	calls     []string
	ignore    bool // accepts the call but does not change status (API bug)
	propagate *fakePanel
}

func (f *fakeBilling) Suspend(_ context.Context, id string) error {
	f.calls = append(f.calls, "suspend "+id)
	if !f.ignore {
		f.status = core.StatusSuspended
		if f.propagate != nil {
			f.propagate.suspended = true
		}
	}
	return nil
}
func (f *fakeBilling) Unsuspend(_ context.Context, id string) error {
	f.calls = append(f.calls, "unsuspend "+id)
	f.status = core.StatusActive
	return nil
}
func (f *fakeBilling) Service(_ context.Context, id string) (core.Service, error) {
	return core.Service{Ref: core.SourceRef{System: "clientxcms", Instance: "main", ID: id}, Status: f.status}, nil
}

type fakePanel struct {
	suspended bool
	calls     []string
}

func (f *fakePanel) Suspend(_ context.Context, id string) error {
	f.calls = append(f.calls, "suspend "+id)
	f.suspended = true
	return nil
}
func (f *fakePanel) Unsuspend(_ context.Context, id string) error {
	f.calls = append(f.calls, "unsuspend "+id)
	f.suspended = false
	return nil
}
func (f *fakePanel) Server(_ context.Context, id string) (core.Server, error) {
	return core.Server{Ref: core.SourceRef{System: "pterodactyl", Instance: "eu", ID: id}, Suspended: f.suspended}, nil
}

func setup(method string) (*core.Inventory, *fakeBilling, *fakePanel, Resolver) {
	svcRef := core.SourceRef{System: "clientxcms", Instance: "main", ID: "1234"}
	srvRef := core.SourceRef{System: "pterodactyl", Instance: "eu", ID: "5"}
	inv := &core.Inventory{
		Services: []core.Service{{Ref: svcRef, Name: "Survie", Status: core.StatusActive}},
		Servers:  []core.Server{{Ref: srvRef, Name: "Survie"}},
		Links:    []core.Link{{Service: svcRef, Server: srvRef, Method: method}},
	}
	p := &fakePanel{}
	b := &fakeBilling{status: core.StatusActive}
	res := func(name string) (any, bool) {
		switch name {
		case "main":
			return b, true
		case "eu":
			return p, true
		}
		return nil, false
	}
	return inv, b, p, res
}

func runner(st store.Store, answers ...string) *Runner {
	i := 0
	return &Runner{
		Store: st, Actor: "keny", Out: &bytes.Buffer{}, Now: time.Now,
		Confirm: func(_, expected string) bool {
			if i >= len(answers) {
				return false
			}
			a := answers[i]
			i++
			return a == expected
		},
	}
}

func steps(t *testing.T, st store.Store) []string {
	t.Helper()
	ev, _ := st.ListAudit(context.Background(), store.AuditFilter{})
	var out []string
	for i := len(ev) - 1; i >= 0; i-- { // oldest first
		out = append(out, ev[i].Target+" "+string(ev[i].Step))
	}
	return out
}

func TestSuspendPropagatedByBilling(t *testing.T) {
	inv, b, p, res := setup(core.LinkExternalID)
	b.propagate = p
	plan, err := NewPlan(inv, Suspend, "clientxcms:main:1234", res)
	if err != nil {
		t.Fatal(err)
	}
	st := memory.New()
	if err := runner(st, "1234").Run(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	if len(p.calls) != 0 {
		t.Errorf("panel should not be called directly: %v", p.calls)
	}
	got := steps(t, st)
	if len(got) != 2 || got[0] != "clientxcms:main:1234 intent" || got[1] != "clientxcms:main:1234 done" {
		t.Errorf("audit = %v", got)
	}
}

func TestSuspendPanelDidNotFollow(t *testing.T) {
	inv, _, p, res := setup(core.LinkServerHint)
	plan, _ := NewPlan(inv, Suspend, "clientxcms:main:1234", res)
	st := memory.New()
	if err := runner(st, "1234", "5").Run(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	if len(p.calls) != 1 || !p.suspended {
		t.Errorf("panel calls = %v", p.calls)
	}
	if got := steps(t, st); len(got) != 4 || got[2] != "pterodactyl:eu:5 intent" {
		t.Errorf("audit = %v", got)
	}
}

func TestPanelSecondConfirmationRefused(t *testing.T) {
	inv, _, p, res := setup(core.LinkExternalID)
	plan, _ := NewPlan(inv, Suspend, "clientxcms:main:1234", res)
	err := runner(memory.New(), "1234", "nope").Run(context.Background(), plan)
	if !errors.Is(err, ErrAborted) || len(p.calls) != 0 {
		t.Fatalf("err = %v, panel calls = %v", err, p.calls)
	}
}

func TestWrongConfirmationDoesNothing(t *testing.T) {
	inv, b, _, res := setup(core.LinkExternalID)
	plan, _ := NewPlan(inv, Suspend, "clientxcms:main:1234", res)
	st := memory.New()
	if err := runner(st, "123").Run(context.Background(), plan); !errors.Is(err, ErrAborted) {
		t.Fatalf("err = %v", err)
	}
	if len(b.calls) != 0 || len(steps(t, st)) != 0 {
		t.Fatal("nothing must happen without confirmation")
	}
}

func TestBillingAcceptsButStatusUnchanged(t *testing.T) {
	inv, b, p, res := setup(core.LinkExternalID)
	b.ignore = true
	plan, _ := NewPlan(inv, Suspend, "clientxcms:main:1234", res)
	st := memory.New()
	err := runner(st, "1234", "5").Run(context.Background(), plan)
	if err == nil {
		t.Fatal("expected verification error")
	}
	if len(p.calls) != 0 {
		t.Error("must stop before touching the panel")
	}
	if got := steps(t, st); len(got) != 3 || got[2] != "clientxcms:main:1234 failed" {
		t.Errorf("audit = %v", got)
	}
}

type brokenStore struct{ *memory.Store }

func (*brokenStore) AppendAudit(context.Context, store.AuditEvent) error { return errors.New("down") }

func TestNoAuditNoAction(t *testing.T) {
	inv, b, _, res := setup(core.LinkExternalID)
	plan, _ := NewPlan(inv, Suspend, "clientxcms:main:1234", res)
	if err := runner(&brokenStore{memory.New()}, "1234").Run(context.Background(), plan); err == nil {
		t.Fatal("expected error")
	}
	if len(b.calls) != 0 {
		t.Fatal("billing called without audit")
	}
}

func TestPlanRefusesProbableLinkAndNoop(t *testing.T) {
	inv, _, _, res := setup(core.LinkProbable)
	if _, err := NewPlan(inv, Suspend, "clientxcms:main:1234", res); !errors.Is(err, ErrNoSafeLink) {
		t.Errorf("probable: err = %v", err)
	}
	inv, _, _, res = setup(core.LinkExternalID)
	if _, err := NewPlan(inv, Unsuspend, "clientxcms:main:1234", res); !errors.Is(err, ErrNotRequired) {
		t.Errorf("noop: err = %v", err)
	}
	if _, err := NewPlan(inv, Suspend, "clientxcms:main:9", res); !errors.Is(err, ErrNoService) {
		t.Errorf("missing: err = %v", err)
	}
}

// TestReserved: nothing is written, not even in the audit log, while another
// operation has the service or its server.
func TestReserved(t *testing.T) {
	inv, b, p, res := setup(core.LinkExternalID)
	b.propagate = p
	plan, err := NewPlan(inv, Suspend, "clientxcms:main:1234", res)
	if err != nil {
		t.Fatal(err)
	}
	st := memory.New()
	k := &turn.Keys{}
	held, _ := k.Take(context.Background(), "pterodactyl:eu:5")
	r := runner(st, "1234", "1234")
	r.Take = k.Take
	if err := r.Run(context.Background(), plan); !errors.Is(err, ErrInUse) || len(b.calls)+len(p.calls)+len(steps(t, st)) != 0 {
		t.Errorf("err %v, billing %v, panel %v", err, b.calls, p.calls)
	}
	held()
	if err := r.Run(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	if held, err = k.Take(context.Background(), "clientxcms:main:1234", "pterodactyl:eu:5"); err != nil {
		t.Errorf("not given back: %v", err)
	}
	pw := &powerPanel{states: []core.PowerState{{State: "running"}}}
	rp, err := NewRestart(context.Background(), inv, "pterodactyl:eu:5", func(string) (any, bool) { return pw, true })
	if err != nil {
		t.Fatal(err)
	}
	rr := &RestartRunner{Runner: *runner(st, "5")}
	rr.Take = k.Take
	if err := rr.Run(context.Background(), rp); !errors.Is(err, ErrInUse) || pw.restarts != 0 {
		t.Errorf("restart: %v, %d", err, pw.restarts)
	}
	r = runner(st, "1234")
	r.Take = func(context.Context, ...string) (func(), error) { return nil, errors.New("database down") }
	if err := r.Run(context.Background(), plan); err == nil || errors.Is(err, ErrInUse) {
		t.Errorf("unreadable store: %v", err)
	}
	held()
}

// What Cairn keeps of a silent source is shown, never acted on.
func TestPlanRefusesASilentSource(t *testing.T) {
	inv, _, _, res := setup(core.LinkExternalID)
	down := *inv
	down.Servers, down.Links = nil, nil
	down.Kept = &core.Kept{Servers: inv.Servers, Links: inv.Links}
	if _, err := NewPlan(&down, Suspend, "clientxcms:main:1234", res); !errors.Is(err, ErrSilent) {
		t.Errorf("panel down: %v", err)
	}
	down = *inv
	down.Services, down.Links = nil, nil
	down.Kept = &core.Kept{Services: inv.Services, Links: inv.Links}
	if _, err := NewPlan(&down, Suspend, "clientxcms:main:1234", res); !errors.Is(err, ErrSilent) {
		t.Errorf("billing down: %v", err)
	}
	if _, err := NewPlan(&down, Suspend, "clientxcms:main:9", res); !errors.Is(err, ErrNoService) {
		t.Errorf("unknown service: %v", err)
	}
}
