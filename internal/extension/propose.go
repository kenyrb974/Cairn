package extension

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// An extension never acts: it proposes, and a person runs the action of
// Cairn with their own rights, or refuses.

const (
	proposalLife   = 7 * 24 * time.Hour
	proposalSnooze = 24 * time.Hour // a refusal is not asked again before
	proposalsOpen  = 20             // per extension
	proposalsRead  = 100
	maxReason      = 500
)

// proposable gives, for each action, what the extension must be able to
// read, and its name for people.
var proposable = map[string]struct{ perm, label string }{
	store.ProposeSuspend:   {PermCustomers, "Suspendre le service"},
	store.ProposeUnsuspend: {PermCustomers, "Réactiver le service"},
	store.ProposeRestart:   {PermInfra, "Redémarrer le serveur"},
}

func (ses *session) propose(ctx context.Context, p protocol.ProposeParams) (any, *protocol.Error) {
	what, ok := proposable[p.Action]
	if !ok {
		return nil, fail(protocol.CodeInvalidParams, "action: unknown "+cut(p.Action, 40))
	}
	if !ses.can(what.perm) {
		return nil, ses.forbidden(what.perm)
	}
	p.Reason = strings.TrimSpace(p.Reason)
	if p.Reason == "" || !utf8.ValidString(p.Reason) || utf8.RuneCountInString(p.Reason) > maxReason {
		return nil, fail(protocol.CodeInvalidParams, "reason: 1 to 500 characters")
	}
	inv, err := ses.r.s.inventory(ctx)
	if err != nil {
		return nil, ses.unavailable(err)
	}
	name, ok := targetName(inv, p.Action, p.Target)
	if !ok {
		return nil, fail(protocol.CodeNotFound, "target: not in the inventory")
	}

	ses.asking.Lock()
	defer ses.asking.Unlock()
	st, id, now := ses.r.s.Store, ses.r.ext.ID, ses.r.s.Now().UTC().Truncate(time.Millisecond)
	list, err := st.Proposals(ctx, id, proposalsRead)
	if err != nil {
		return nil, ses.unavailable(err)
	}
	open := 0
	for _, old := range list {
		state := old.Now(now)
		if state == store.ProposalOpen {
			open++
		}
		if old.Action == p.Action && old.Target == p.Target &&
			(state == store.ProposalOpen || state == store.ProposalRefused && now.Sub(*old.DecidedAt) < proposalSnooze) {
			return proposalOf(old, now), nil
		}
	}
	if open >= proposalsOpen {
		return nil, fail(protocol.CodeQuota, "too many open proposals: 20 at most")
	}
	n := store.Proposal{ID: rand.Text(), Extension: id, Action: p.Action, Target: p.Target, Reason: p.Reason, State: store.ProposalOpen, CreatedAt: now, ExpiresAt: now.Add(proposalLife)}
	if err := st.AddProposal(ctx, n); err != nil {
		return nil, ses.unavailable(err)
	}
	if err := st.AppendAudit(ctx, store.AuditEvent{Time: now, Actor: "extension:" + id, Action: "proposal.add", Target: p.Target, Step: store.StepDone, OpID: n.ID[:12],
		Detail: p.Action + " : " + cut(p.Reason, 200)}); err != nil { // it changes nothing by itself
		ses.r.s.Logf("extension %s : audit : %v", id, err)
	}
	ses.r.log.add(now, "cairn", fmt.Sprintf("demande faite : %s %s", p.Action, p.Target))
	if ses.alerts.take(now) && ses.r.s.Alerts.Enabled() {
		ses.r.s.Alerts.Extension(ctx, ses.m.Name, "Demande à approuver dans Cairn", []string{what.label + " " + name, "Motif donné : " + cut(p.Reason, 200)}, false)
	}
	return proposalOf(n, now), nil
}

func targetName(inv *core.Inventory, action, ref string) (string, bool) {
	if action == store.ProposeRestart {
		i := slices.IndexFunc(inv.Servers, func(s core.Server) bool { return s.Ref.String() == ref })
		if i < 0 {
			return "", false
		}
		return cut(inv.Servers[i].Name+" ("+ref+")", 200), true
	}
	i := slices.IndexFunc(inv.Services, func(s core.Service) bool { return s.Ref.String() == ref })
	if i < 0 {
		return "", false
	}
	return cut(inv.Services[i].Name+" ("+ref+")", 200), true
}

func (ses *session) proposals(ctx context.Context) (any, *protocol.Error) {
	list, err := ses.r.s.Store.Proposals(ctx, ses.r.ext.ID, proposalsRead)
	if err != nil {
		return nil, ses.unavailable(err)
	}
	out := protocol.Proposals{Proposals: []protocol.Proposal{}}
	for _, p := range list {
		out.Proposals = append(out.Proposals, proposalOf(p, ses.r.s.Now()))
	}
	return out, nil
}

// proposalOf does not say who decided.
func proposalOf(p store.Proposal, now time.Time) protocol.Proposal {
	return protocol.Proposal{ID: p.ID, Action: p.Action, Target: p.Target, Reason: p.Reason, State: p.Now(now), CreatedAt: p.CreatedAt, ExpiresAt: p.ExpiresAt, DecidedAt: p.DecidedAt}
}

// MayPropose reports whether an extension is still allowed to: what one
// proposed before it was turned off or revoked cannot be approved.
func MayPropose(e store.Extension) bool {
	return e.Enabled && e.RevokedAt == nil && slices.Contains(e.Granted, PermPropose)
}
