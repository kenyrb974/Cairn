// Package action runs synchronised suspend / unsuspend operations:
// plan, explicit confirmation, billing first, verification, optional direct
// panel action after a second confirmation, and an audit entry before and
// after every write.
package action

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

type Op string

const (
	Suspend   Op = "suspend"
	Unsuspend Op = "unsuspend"
)

// Billing is what an action needs from a billing adapter.
type Billing interface {
	core.Suspender
	core.ServiceReader
}

// Panel is what an action needs from a panel adapter.
type Panel interface {
	core.Suspender
	core.ServerReader
}

// Plan describes what Cairn is about to do. It is printed before asking.
type Plan struct {
	Op      Op
	Service core.Service
	Server  core.Server
	Link    core.Link
	billing Billing
	panel   Panel
}

// Resolver gives the adapter for a source instance name.
type Resolver func(instance string) (any, bool)

var (
	ErrNoService   = errors.New("service not found in the inventory")
	ErrNoSafeLink  = errors.New("no safe link between this service and a server")
	ErrNotCapable  = errors.New("adapter does not support actions")
	ErrNotRequired = errors.New("nothing to do")
	ErrAborted     = errors.New("aborted: confirmation did not match")
)

// NewPlan finds the service and its server. Only safe links (mapping,
// external_id, server hint) are accepted.
func NewPlan(inv *core.Inventory, op Op, serviceRef string, resolve Resolver) (*Plan, error) {
	var svc *core.Service
	for i := range inv.Services {
		if inv.Services[i].Ref.String() == serviceRef {
			svc = &inv.Services[i]
		}
	}
	if svc == nil {
		return nil, fmt.Errorf("%w: %s", ErrNoService, serviceRef)
	}
	var link *core.Link
	for i := range inv.Links {
		if inv.Links[i].Service == svc.Ref {
			link = &inv.Links[i]
		}
	}
	if link == nil || !link.Safe() {
		return nil, fmt.Errorf("%w: %s", ErrNoSafeLink, serviceRef)
	}
	var srv *core.Server
	for i := range inv.Servers {
		if inv.Servers[i].Ref == link.Server {
			srv = &inv.Servers[i]
		}
	}
	if srv == nil {
		return nil, fmt.Errorf("%w: server %s missing", ErrNoSafeLink, link.Server)
	}
	b, _ := resolve(svc.Ref.Instance)
	billing, ok := b.(Billing)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotCapable, svc.Ref.Instance)
	}
	p, _ := resolve(srv.Ref.Instance)
	panel, ok := p.(Panel)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotCapable, srv.Ref.Instance)
	}
	if op == Suspend && svc.Status == core.StatusSuspended && srv.Suspended ||
		op == Unsuspend && svc.Status == core.StatusActive && !srv.Suspended {
		return nil, fmt.Errorf("%w: service and server are already in the target state", ErrNotRequired)
	}
	return &Plan{Op: op, Service: *svc, Server: *srv, Link: *link, billing: billing, panel: panel}, nil
}

// Describe prints the plan in French for the operator.
func (p *Plan) Describe(w io.Writer) {
	verb := map[Op]string{Suspend: "Suspendre", Unsuspend: "Réactiver"}[p.Op]
	fmt.Fprintf(w, "%s le service %s (%q)\n", verb, p.Service.Ref, p.Service.Name)
	fmt.Fprintf(w, "  facturation : %s, statut actuel %s\n", p.Service.Ref, p.Service.Status)
	fmt.Fprintf(w, "  serveur lié : %s (%q), suspendu=%v, lien par %s\n", p.Server.Ref, p.Server.Name, p.Server.Suspended, p.Link.Method)
	fmt.Fprintln(w, "Étapes : 1) action dans la facturation  2) vérification  3) si le panel n'a pas suivi, action directe sur le panel (nouvelle confirmation)")
}

// Runner executes a plan. Every write is preceded by an "intent" audit
// event; if that event cannot be written, nothing is done.
type Runner struct {
	Store   store.Store
	Actor   string
	Out     io.Writer
	Confirm func(prompt, expected string) bool
	Now     func() time.Time
	Settle  time.Duration // wait before re-reading the panel
}

func (r *Runner) Run(ctx context.Context, p *Plan) error {
	if r.Actor == "" {
		return errors.New("actor is required for the audit log")
	}
	if !r.Confirm(fmt.Sprintf("Pour confirmer, retape l'identifiant du service (%s) : ", p.Service.Ref.ID), p.Service.Ref.ID) {
		return ErrAborted
	}
	opID := newOpID()

	// 1. Billing.
	target := p.Service.Ref.String()
	if err := r.write(ctx, opID, target, p.Op, func() error { return r.call(ctx, p.billing, p.Op, p.Service.Ref.ID) }); err != nil {
		return fmt.Errorf("billing: %w", err)
	}

	// 2. Verify billing, then panel.
	want := map[Op]core.ServiceStatus{Suspend: core.StatusSuspended, Unsuspend: core.StatusActive}[p.Op]
	svc, err := p.billing.Service(ctx, p.Service.Ref.ID)
	if err != nil {
		return fmt.Errorf("billing verification: %w", err)
	}
	if svc.Status != want {
		detail := fmt.Sprintf("billing accepted the request but the service status is %q, expected %q", svc.Status, want)
		r.audit(ctx, opID, target, p.Op, store.StepFailed, "verify: "+detail)
		return errors.New(detail)
	}
	fmt.Fprintf(r.Out, "Facturation : statut %s ✓\n", svc.Status)

	if r.Settle > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(r.Settle):
		}
	}
	srv, err := p.panel.Server(ctx, p.Server.Ref.ID)
	if err != nil {
		return fmt.Errorf("panel verification: %w", err)
	}
	wantSusp := p.Op == Suspend
	if srv.Suspended == wantSusp {
		fmt.Fprintf(r.Out, "Panel : serveur %s suspendu=%v ✓ (propagé par la facturation)\n", srv.Ref, srv.Suspended)
		return nil
	}

	// 3. Panel did not follow: direct action after a second confirmation.
	fmt.Fprintf(r.Out, "Le panel n'a pas suivi : serveur %s suspendu=%v.\n", srv.Ref, srv.Suspended)
	if !r.Confirm(fmt.Sprintf("Agir directement sur le panel ? Retape l'identifiant du serveur (%s) : ", srv.Ref.ID), srv.Ref.ID) {
		return fmt.Errorf("panel not updated: %w", ErrAborted)
	}
	ptarget := srv.Ref.String()
	if err := r.write(ctx, opID, ptarget, p.Op, func() error { return r.call(ctx, p.panel, p.Op, srv.Ref.ID) }); err != nil {
		return fmt.Errorf("panel: %w", err)
	}
	srv, err = p.panel.Server(ctx, srv.Ref.ID)
	if err != nil {
		return fmt.Errorf("panel verification: %w", err)
	}
	if srv.Suspended != wantSusp {
		detail := fmt.Sprintf("panel accepted the request but suspended=%v", srv.Suspended)
		r.audit(ctx, opID, ptarget, p.Op, store.StepFailed, "verify: "+detail)
		return errors.New(detail)
	}
	fmt.Fprintf(r.Out, "Panel : serveur %s suspendu=%v ✓\n", srv.Ref, srv.Suspended)
	return nil
}

// write records the intent, runs fn, records the result.
func (r *Runner) write(ctx context.Context, opID, target string, op Op, fn func() error) error {
	if err := r.audit(ctx, opID, target, op, store.StepIntent, ""); err != nil {
		return fmt.Errorf("audit log unavailable, nothing was done: %w", err)
	}
	if err := fn(); err != nil {
		r.audit(ctx, opID, target, op, store.StepFailed, err.Error())
		return err
	}
	return r.audit(ctx, opID, target, op, store.StepDone, "")
}

func (r *Runner) audit(ctx context.Context, opID, target string, op Op, step store.AuditStep, detail string) error {
	if len(detail) > 300 {
		detail = detail[:300]
	}
	// The result entry must be written even if ctx was cancelled mid-way.
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return r.Store.AppendAudit(actx, store.AuditEvent{
		Time: r.Now(), Actor: r.Actor, Action: string(op), Target: target, Step: step, OpID: opID, Detail: detail,
	})
}

func (r *Runner) call(ctx context.Context, s core.Suspender, op Op, id string) error {
	if op == Suspend {
		return s.Suspend(ctx, id)
	}
	return s.Unsuspend(ctx, id)
}

func newOpID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
