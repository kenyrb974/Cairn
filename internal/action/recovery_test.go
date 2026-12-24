package action

import (
	"context"
	"errors"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// lostReply applies the write but the answer never comes back (timeout).
type lostReply struct {
	*fakeBilling
	apply   bool
	readErr error
}

func (l *lostReply) Suspend(ctx context.Context, id string) error {
	if l.apply {
		l.fakeBilling.Suspend(ctx, id)
	}
	return errors.New("timeout awaiting response headers")
}

func (l *lostReply) Service(ctx context.Context, id string) (core.Service, error) {
	if l.readErr != nil {
		return core.Service{}, l.readErr
	}
	return l.fakeBilling.Service(ctx, id)
}

func lostPlan(t *testing.T, apply bool, readErr error) (*Plan, *fakePanel) {
	t.Helper()
	inv, b, p, res := setup(core.LinkExternalID)
	b.propagate = p
	plan, err := NewPlan(inv, Suspend, "clientxcms:main:1234", res)
	if err != nil {
		t.Fatal(err)
	}
	plan.billing = &lostReply{fakeBilling: b, apply: apply, readErr: readErr}
	return plan, p
}

// The write went through although its answer was lost: re-reading says so.
func TestLostReplyIsVerified(t *testing.T) {
	st := memory.New()
	plan, panel := lostPlan(t, true, nil)
	if err := runner(st, "1234").Run(context.Background(), plan); err != nil {
		t.Fatalf("applied and verified, got %v", err)
	}
	if !panel.suspended {
		t.Fatal("panel")
	}
	if got := steps(t, st); got[len(got)-1] != "clientxcms:main:1234 done" {
		t.Fatalf("audit = %v", got)
	}
}

func TestLostReplyNotApplied(t *testing.T) {
	st := memory.New()
	plan, _ := lostPlan(t, false, nil)
	if err := runner(st, "1234").Run(context.Background(), plan); err == nil {
		t.Fatal("not applied: must fail")
	}
	if got := steps(t, st); len(got) != 2 || got[1] != "clientxcms:main:1234 failed" {
		t.Fatalf("audit = %v", got)
	}
}

// When the state cannot be read back, the audit log must say it is unknown
// instead of a plain success or failure.
func TestUnknownOutcomeIsAudited(t *testing.T) {
	st := memory.New()
	plan, _ := lostPlan(t, true, errors.New("connection refused"))
	err := runner(st, "1234").Run(context.Background(), plan)
	if !errors.Is(err, ErrUnknownOutcome) {
		t.Fatalf("err = %v", err)
	}
	ev, _ := st.ListAudit(context.Background(), store.AuditFilter{})
	if len(ev) != 2 {
		t.Fatalf("audit = %+v", ev)
	}
}

// A failed check after a successful write leaves a trace too.
func TestFailedVerificationIsAudited(t *testing.T) {
	st := memory.New()
	inv, b, _, res := setup(core.LinkExternalID)
	plan, err := NewPlan(inv, Suspend, "clientxcms:main:1234", res)
	if err != nil {
		t.Fatal(err)
	}
	plan.billing = &readFails{b}
	if err := runner(st, "1234").Run(context.Background(), plan); err == nil {
		t.Fatal("expected an error")
	}
	if got := steps(t, st); len(got) != 3 || got[2] != "clientxcms:main:1234 failed" {
		t.Fatalf("audit = %v", got)
	}
}

type readFails struct{ *fakeBilling }

func (readFails) Service(context.Context, string) (core.Service, error) {
	return core.Service{}, errors.New("connection refused")
}
