package action

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

const Restart Op = "restart"

// PowerPanel is what a restart needs from a panel adapter.
type PowerPanel interface {
	core.ServerReader
	core.Restarter
}

var (
	ErrNoServer  = errors.New("server not found in the inventory")
	ErrSuspended = errors.New("the server is suspended")
	// ErrInstalling: restarting would break what the panel is doing.
	ErrInstalling = errors.New("the panel is installing the server")
)

// RestartPlan is a server and its state, read from the panel just now.
type RestartPlan struct {
	Server core.Server
	Before core.PowerState
	panel  PowerPanel
}

// NewRestart reads the server on its panel. It changes nothing.
func NewRestart(ctx context.Context, inv *core.Inventory, serverRef string, resolve Resolver) (*RestartPlan, error) {
	inv = inv.Known() // the panel may be back: it says below what the server is now
	var ref *core.SourceRef
	for i := range inv.Servers {
		if inv.Servers[i].Ref.String() == serverRef {
			ref = &inv.Servers[i].Ref
		}
	}
	if v, ok := inv.VPS(serverRef); ok { // never the other VMs: they are the hoster's
		ref = &v.Ref
	}
	if ref == nil {
		return nil, fmt.Errorf("%w: %s", ErrNoServer, serverRef)
	}
	panel, ok := adapterOf(*ref, resolve).(PowerPanel)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotCapable, ref.Instance)
	}
	srv, err := panel.Server(ctx, ref.ID)
	if err != nil {
		return nil, err
	}
	if srv.Suspended {
		return nil, fmt.Errorf("%w: %s", ErrSuspended, serverRef)
	}
	before, err := panel.PowerState(ctx, srv)
	if err != nil {
		return nil, err
	}
	if before.State == "installing" {
		return nil, fmt.Errorf("%w: %s", ErrInstalling, serverRef)
	}
	return &RestartPlan{Server: srv, Before: before, panel: panel}, nil
}

// restarted reports that now is a newer process than before. An uptime
// that did not go down may be an answer the panel kept from earlier.
// Without uptimes, the panel's own answer is the proof, or a stop seen since.
func restarted(before, now core.PowerState, answered, stopped bool) bool {
	if !up(now.State) {
		return false
	}
	if before.State == "offline" {
		return true
	}
	if now.NoUptime {
		return answered || stopped
	}
	return now.Uptime < before.Uptime
}

// RestartRunner restarts one server: confirmation, intent in the audit
// log, order to the panel, then the panel is read until the new process
// shows, for Watch at most, and for Settle more to see that it stays up.
type RestartRunner struct {
	Runner
	Watch  time.Duration
	Every  time.Duration
	Settle time.Duration
}

// Run sends the order once, never again. ErrUnknownOutcome means that the
// restart was asked, or may have been, but was not seen.
func (r *RestartRunner) Run(ctx context.Context, p *RestartPlan) error {
	if r.Actor == "" {
		return errors.New("actor is required for the audit log")
	}
	id := p.Server.Ref.ID
	if !r.Confirm(fmt.Sprintf("Pour confirmer, retape l'identifiant du serveur (%s) : ", id), id) {
		return ErrAborted
	}
	release, err := r.reserve(ctx, p.Server.Ref.String())
	if err != nil {
		return err
	}
	defer release()
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("stopped, nothing was done: %w", err)
	}
	opID, target := newOpID(), p.Server.Ref.String()
	if err := r.audit(ctx, opID, target, Restart, store.StepIntent, ""); err != nil {
		return fmt.Errorf("audit log unavailable, nothing was done: %w", err)
	}
	wctx, cancel := followThrough(ctx)
	sent := p.panel.Restart(wctx, p.Server)
	cancel()
	if sent != nil && (refused(sent) || errors.Is(sent, core.ErrNoPower)) {
		r.audit(ctx, opID, target, Restart, store.StepFailed, sent.Error())
		return sent
	}

	last, seen := r.watch(ctx, p, sent == nil)
	if seen && !up(last) {
		r.audit(ctx, opID, target, Restart, store.StepUnknown, "the server restarted, then stopped; last state: "+last)
		return ErrStopped
	}
	if seen {
		detail := "state read back: " + last
		if sent != nil {
			detail = "answered with an error but the server did restart: " + sent.Error()
		}
		return r.audit(ctx, opID, target, Restart, store.StepDone, detail)
	}
	detail := "the panel accepted the order, but the restart was not seen; last state: " + last
	if sent != nil {
		detail = sent.Error() + "; restart not seen; last state: " + last
	}
	r.audit(ctx, opID, target, Restart, store.StepUnknown, detail)
	if sent != nil {
		return fmt.Errorf("%w: %w", ErrUnknownOutcome, sent)
	}
	if last == "offline" {
		return ErrDown
	}
	return ErrNotSeen
}

// ErrNotSeen: the panel accepted the restart, but the server had not come
// back when Cairn stopped looking. A server may take minutes to stop.
var ErrNotSeen = errors.New("restart accepted, not seen yet")

// ErrDown: the server was still stopped when Cairn stopped looking. The new
// process may have fallen before the panel, which keeps its answers for
// 20 seconds, showed it.
var ErrDown = errors.New("restart accepted, the server is down")

// ErrStopped: the server did restart, then went down by itself.
var ErrStopped = errors.New("restarted, then stopped")

func up(state string) bool { return state == "running" || state == "starting" }

// watch reads the state until the restart shows, then until Settle is over.
// It returns the last state read, or why it could not be read.
func (r *RestartRunner) watch(ctx context.Context, p *RestartPlan, answered bool) (last string, seen bool) {
	last = "not read"
	outer := ctx
	ctx, cancel := context.WithTimeout(ctx, r.Watch)
	defer cancel()
	stopped := false
	for {
		now, err := p.panel.PowerState(ctx, p.Server)
		switch {
		case err == nil:
			last = now.State
			stopped = stopped || last == "offline"
			if restarted(p.Before, now, answered, stopped) {
				return r.settle(outer, p, last), true
			}
		case ctx.Err() == nil:
			last = "not readable: " + err.Error()
		}
		select {
		case <-ctx.Done():
			return last, false
		case <-time.After(r.Every):
		}
	}
}

// settle returns the last state read: at once when the server went down.
func (r *RestartRunner) settle(ctx context.Context, p *RestartPlan, last string) string {
	ctx, cancel := context.WithTimeout(ctx, r.Settle)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return last
		case <-time.After(r.Every):
		}
		if now, err := p.panel.PowerState(ctx, p.Server); err == nil {
			if last = now.State; !up(last) {
				return last
			}
		}
	}
}
