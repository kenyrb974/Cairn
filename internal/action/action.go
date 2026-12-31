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
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/turn"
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

// Resolver gives the adapter for a source instance name, or for
// ExtensionName.
type Resolver func(instance string) (any, bool)

var (
	ErrNoService  = errors.New("service not found in the inventory")
	ErrNoSafeLink = errors.New("no safe link between this service and a server")
	// ErrSilent: the source of the service, or of its server, did not answer
	// the last reading.
	ErrSilent      = errors.New("the source did not answer the last reading")
	ErrNotCapable  = errors.New("adapter does not support actions")
	ErrNotRequired = errors.New("nothing to do")
	ErrAborted     = errors.New("aborted: confirmation did not match")
	// ErrUnknownOutcome: the request may or may not have been applied, and
	// the state could not be read back.
	ErrUnknownOutcome = errors.New("unknown outcome, check the source before trying again")
	// ErrInUse: a longer operation, such as a copy, works on this server.
	ErrInUse = errors.New("another operation is using this server")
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
		if slices.ContainsFunc(inv.Known().Services, func(s core.Service) bool { return s.Ref.String() == serviceRef }) {
			return nil, fmt.Errorf("%w: %s", ErrSilent, serviceRef)
		}
		return nil, fmt.Errorf("%w: %s", ErrNoService, serviceRef)
	}
	var link *core.Link
	for i := range inv.Links {
		if inv.Links[i].Service == svc.Ref {
			link = &inv.Links[i]
		}
	}
	if link == nil || !link.Safe() {
		if slices.ContainsFunc(inv.Known().Links, func(l core.Link) bool { return l.Service == svc.Ref && l.Safe() }) {
			return nil, fmt.Errorf("%w: %s", ErrSilent, serviceRef)
		}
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
	billing, ok := adapterOf(svc.Ref, resolve).(Billing)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotCapable, svc.Ref.Instance)
	}
	panel, ok := adapterOf(srv.Ref, resolve).(Panel)
	if !ok || srv.Ref.System == core.SystemExtension { // it never suspends
		return nil, fmt.Errorf("%w: %s", ErrNotCapable, srv.Ref.Instance)
	}
	if op == Suspend && svc.Status == core.StatusSuspended && srv.Suspended ||
		op == Unsuspend && svc.Status == core.StatusActive && !srv.Suspended {
		return nil, fmt.Errorf("%w: service and server are already in the target state", ErrNotRequired)
	}
	return &Plan{Op: op, Service: *svc, Server: *srv, Link: *link, billing: billing, panel: panel}, nil
}

// adapterOf gives the adapter of what a reference names.
func adapterOf(ref core.SourceRef, resolve Resolver) any {
	name := ref.Instance
	if ref.System == core.SystemExtension {
		name = ExtensionName(name)
	}
	if a, ok := resolve(name); ok {
		return a
	}
	return nil
}

// ExtensionName is what an extension is resolved by. No
// source can bear such a name.
func ExtensionName(id string) string { return core.SystemExtension + ":" + id }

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
//
// Once a write is sent it is followed to its result, even if ctx ends
// (Cairn is being stopped): only the steps that have not begun are given up.
type Runner struct {
	Store   store.Store
	Actor   string
	Out     io.Writer
	Confirm func(prompt, expected string) bool
	Now     func() time.Time
	Settle  time.Duration // wait before re-reading the panel
	// Take reserves what is acted on (nil: nobody else can). It answers
	// turn.ErrHeld when a longer operation has it.
	Take func(ctx context.Context, names ...string) (release func(), err error)
	// Still judges the service read again right before the first write: an
	// error gives the plan up (nil: the person who confirmed has judged).
	Still func(core.Service) error
}

// reserve is Take, once the person confirmed.
func (r *Runner) reserve(ctx context.Context, names ...string) (func(), error) {
	if r.Take == nil {
		return func() {}, nil
	}
	release, err := r.Take(ctx, names...)
	if errors.Is(err, turn.ErrHeld) {
		return nil, ErrInUse
	}
	if err != nil {
		return nil, fmt.Errorf("reservation impossible, nothing was done: %w", err)
	}
	return release, nil
}

func (r *Runner) Run(ctx context.Context, p *Plan) error {
	if r.Actor == "" {
		return errors.New("actor is required for the audit log")
	}
	if !r.Confirm(fmt.Sprintf("Pour confirmer, retape l'identifiant du service (%s) : ", p.Service.Ref.ID), p.Service.Ref.ID) {
		return ErrAborted
	}
	release, err := r.reserve(ctx, p.Service.Ref.String(), p.Server.Ref.String())
	if err != nil {
		return err
	}
	defer release()
	if r.Still != nil {
		svc, err := p.billing.Service(ctx, p.Service.Ref.ID)
		if err != nil {
			return fmt.Errorf("service not read again, nothing was done: %w", err)
		}
		if err := r.Still(svc); err != nil {
			return err
		}
	}
	opID := newOpID()

	// 1. Billing.
	target := p.Service.Ref.String()
	want := map[Op]core.ServiceStatus{Suspend: core.StatusSuspended, Unsuspend: core.StatusActive}[p.Op]
	err = r.write(ctx, opID, target, p.Op,
		func(ctx context.Context) error { return r.call(ctx, p.billing, p.Op, p.Service.Ref.ID) },
		func(ctx context.Context) (bool, error) {
			svc, err := p.billing.Service(ctx, p.Service.Ref.ID)
			return svc.Status == want, err
		})
	if err != nil {
		return fmt.Errorf("billing: %w", err)
	}

	// 2. Verify billing, then panel.
	vctx, cancel := followThrough(ctx)
	defer cancel()
	svc, err := p.billing.Service(vctx, p.Service.Ref.ID)
	if err != nil {
		r.audit(ctx, opID, target, p.Op, store.StepFailed, "verify: "+err.Error())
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
			r.audit(ctx, opID, p.Server.Ref.String(), p.Op, store.StepFailed, "verify: stopped before checking the panel")
			return fmt.Errorf("panel not checked: %w", ctx.Err())
		case <-time.After(r.Settle):
		}
	}
	ptarget := p.Server.Ref.String()
	srv, err := p.panel.Server(ctx, p.Server.Ref.ID)
	if err != nil {
		r.audit(ctx, opID, ptarget, p.Op, store.StepFailed, "verify: "+err.Error())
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
	id := srv.Ref.ID
	err = r.write(ctx, opID, ptarget, p.Op,
		func(ctx context.Context) error { return r.call(ctx, p.panel, p.Op, id) },
		func(ctx context.Context) (bool, error) {
			srv, err := p.panel.Server(ctx, id)
			return srv.Suspended == wantSusp, err
		})
	if err != nil {
		return fmt.Errorf("panel: %w", err)
	}
	pctx, pcancel := followThrough(ctx)
	defer pcancel()
	srv, err = p.panel.Server(pctx, id)
	if err != nil {
		r.audit(ctx, opID, ptarget, p.Op, store.StepFailed, "verify: "+err.Error())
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

// followTimeout bounds a write or a check that outlives its context.
const followTimeout = 45 * time.Second

func followThrough(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), followTimeout)
}

// refused reports an answer that says the request was not applied, unlike
// a timeout, a cut connection or a 5xx, which prove nothing.
func refused(err error) bool {
	var se *httpx.StatusError
	var no *core.Refusal
	return errors.As(err, &se) && se.Code < 500 || errors.As(err, &no)
}

// write records the intent, runs fn, records the result. When the answer
// proves nothing, applied reads the real state.
func (r *Runner) write(ctx context.Context, opID, target string, op Op, fn func(context.Context) error, applied func(context.Context) (bool, error)) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("stopped, nothing was done: %w", err)
	}
	if err := r.audit(ctx, opID, target, op, store.StepIntent, ""); err != nil {
		return fmt.Errorf("audit log unavailable, nothing was done: %w", err)
	}
	wctx, cancel := followThrough(ctx)
	err := fn(wctx)
	cancel()
	if err == nil {
		return r.audit(ctx, opID, target, op, store.StepDone, "")
	}
	if !refused(err) {
		cctx, cancel := followThrough(ctx)
		ok, cerr := applied(cctx)
		cancel()
		switch {
		case cerr != nil:
			r.audit(ctx, opID, target, op, store.StepUnknown, err.Error()+"; state not readable: "+cerr.Error())
			return fmt.Errorf("%w: %w", ErrUnknownOutcome, err)
		case ok:
			return r.audit(ctx, opID, target, op, store.StepDone, "answered with an error but the state read back is right: "+err.Error())
		}
	}
	r.audit(ctx, opID, target, op, store.StepFailed, err.Error())
	return err
}

func (r *Runner) audit(ctx context.Context, opID, target string, op Op, step store.AuditStep, detail string) error {
	if len(detail) > 300 {
		detail = strings.ToValidUTF8(detail[:300], "")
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
