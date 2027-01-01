package extension

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// An extension asks for an action, and a person runs it with their own
// rights, or refuses. For the actions that can be undone, an administrator
// may let Cairn do it at once, so many times an hour. In both cases it is
// Cairn that acts, by its ordinary way: nothing leads from an extension to a
// system.

const (
	proposalLife   = 7 * 24 * time.Hour
	proposalSnooze = 24 * time.Hour // a refusal is not asked again before
	proposalsOpen  = 20             // per extension, and as many for its customers together
	customerOpen   = 3              // of these, for each customer
	proposalsRead  = 100
	maxReason      = 500
	maxKeep        = 100
	autoPause      = 5 * time.Minute // between two actions on the same target
	// MaxAutoPerHour is the most an administrator can allow.
	MaxAutoPerHour     = 60
	DefaultAutoPerHour = 10
)

// proposable gives, for each action, what the extension must be able to
// read, and its name for people.
var proposable = map[string]struct {
	perm, label string
	auto        bool // may be allowed in advance
}{
	store.ProposeSuspend:   {PermCustomers, "Suspendre le service", false},
	store.ProposeUnsuspend: {PermCustomers, "Réactiver le service", false},
	store.ProposeRestart:   {PermInfra, "Redémarrer le serveur", true},
	store.ProposeBackup:    {PermInfra, "Sauvegarder le serveur", true},
	store.ProposeJob:       {PermJobs, "Lancer un travail de l'extension", true},
}

func (ses *session) propose(ctx context.Context, p protocol.ProposeParams) (any, *protocol.Error) {
	what, ok := proposable[p.Action]
	if !ok {
		return nil, fail(protocol.CodeInvalidParams, "action: unknown "+cut(p.Action, 40))
	}
	customer := ses.customer
	switch {
	case customer == "" && p.Customer != "":
		if customer = p.Customer; !ses.can(PermEntries) {
			return nil, ses.forbidden(PermEntries)
		}
	case customer == "" && !ses.can(what.perm):
		return nil, ses.forbidden(what.perm)
	case p.Customer != "" && p.Customer != customer:
		return nil, fail(protocol.CodeForbidden, "customer: another one")
	}
	p.Reason = strings.TrimSpace(p.Reason)
	if p.Reason == "" || !utf8.ValidString(p.Reason) || utf8.RuneCountInString(p.Reason) > maxReason {
		return nil, fail(protocol.CodeInvalidParams, "reason: 1 to 500 characters")
	}
	if p.Keep < 0 || p.Keep > maxKeep || p.Keep > 0 && p.Action != store.ProposeBackup {
		return nil, fail(protocol.CodeInvalidParams, "keep: for server.backup, 100 at most")
	}
	st, id, now := ses.r.s.Store, ses.r.ext.ID, ses.r.s.Now().UTC().Truncate(time.Millisecond)
	n := store.Proposal{ID: rand.Text(), Extension: id, Action: p.Action, Target: p.Target, Reason: p.Reason, State: store.ProposalOpen, CreatedAt: now, ExpiresAt: now.Add(proposalLife), Customer: customer}
	name, bad := ses.target(ctx, &n, p)
	if bad != nil {
		return nil, bad
	}
	ext, err := st.ExtensionByID(ctx, id) // what is allowed may have changed since it started
	if err != nil {
		return nil, ses.unavailable(err)
	}

	if slices.Contains(ext.Auto, store.AllowRotate) {
		n.Keep = p.Keep
	}

	ses.r.asking.Lock()
	defer ses.r.asking.Unlock()
	list, err := st.Proposals(ctx, id, 3*proposalsRead) // those of the last hour included
	if err != nil {
		return nil, ses.unavailable(err)
	}
	open, mine, done, again := 0, 0, 0, false
	for _, old := range list {
		state := old.Now(now)
		if state == store.ProposalOpen && (old.Customer != "") == (n.Customer != "") {
			open++
			if old.Customer == n.Customer {
				mine++
			}
		}
		same := old.Action == n.Action && old.Target == n.Target && old.Key == n.Key
		if same && old.Customer == n.Customer &&
			(state == store.ProposalOpen || state == store.ProposalRunning || state == store.ProposalRefused && now.Sub(*old.DecidedAt) < proposalSnooze) {
			return ses.proposalOf(old, now), nil
		}
		if old.Auto && now.Sub(old.CreatedAt) < time.Hour {
			done++
			again = again || same && now.Sub(old.CreatedAt) < autoPause
		}
		// Or by a person, who approved the same thing.
		acted := state == store.ProposalDone || state == store.ProposalUnknown || state == store.ProposalFailed
		again = again || same && acted && old.DecidedAt != nil && now.Sub(*old.DecidedAt) < autoPause
	}
	n.Auto = MayPropose(ext) && what.auto && slices.Contains(ext.Auto, n.Action) && done < ext.AutoPerHour && ses.r.s.canAct(n.Action)
	switch {
	case n.Auto && again:
		return nil, fail(protocol.CodeRateLimited, "done a moment ago: once in 5 minutes for the same target")
	case n.Auto:
		n.State = store.ProposalRunning
	case open >= proposalsOpen || n.Customer != "" && mine >= customerOpen:
		return nil, fail(protocol.CodeQuota, "too many open proposals: 20 at most, 3 for a customer")
	}
	if err := st.AddProposal(ctx, n); err != nil {
		return nil, ses.unavailable(err)
	}
	detail := p.Action + " : " + cut(p.Reason, 200)
	if n.Customer != "" {
		detail = "pour le client " + n.Customer + ", " + detail
	}
	if n.Auto {
		detail = "sans approbation, " + detail
	}
	if err := st.AppendAudit(ctx, store.AuditEvent{Time: now, Actor: "extension:" + id, Action: "proposal.add", Target: n.Target, Step: store.StepDone, OpID: n.ID[:12],
		Detail: detail}); err != nil {
		ses.r.s.Logf("extension %s : audit : %v", id, err) // the action writes its own intent before it starts
	}
	ses.r.log.add(now, "cairn", fmt.Sprintf("demande faite : %s %s", p.Action, n.Target))
	if n.Auto {
		return ses.proposalOf(ses.r.s.startAuto(ctx, n, name), now), nil
	}
	if ses.alerts.take(now) && ses.r.s.Alerts.Enabled() {
		ses.r.s.Alerts.Extension(ctx, ses.m.Name, "Demande à approuver dans Cairn", []string{what.label + " " + name, "Motif donné : " + cut(p.Reason, 200)}, false)
	}
	return ses.proposalOf(n, now), nil
}

// target checks what the action is about, and completes n. The name is for
// people.
func (ses *session) target(ctx context.Context, n *store.Proposal, p protocol.ProposeParams) (name string, _ *protocol.Error) {
	gone := fail(protocol.CodeNotFound, "target: not in the inventory")
	if p.Action == store.ProposeJob {
		d, ok := ses.m.job(p.Target)
		switch {
		case !ok || !slices.Contains(ses.r.ext.Granted, PermJobs):
			return "", fail(protocol.CodeInvalidParams, "target: job not declared in jobs, or without jobs:run")
		case len(p.Key) > maxJobKey || !utf8.ValidString(p.Key):
			return "", fail(protocol.CodeInvalidParams, "key: 100 bytes at most")
		case len(p.Args) > maxJobArgs:
			return "", fail(protocol.CodeQuota, "args larger than 16 KiB")
		}
		n.Title, n.Key, n.Args = d.Label, p.Key, string(p.Args)
		return d.Label, nil
	}
	if p.Action == store.ProposeBackup {
		n.Title = ses.m.Name
	}
	if p.Key != "" || len(p.Args) > 0 {
		return "", fail(protocol.CodeInvalidParams, "key, args: only for job.run")
	}
	inv, err := ses.r.s.inventory(ctx)
	if err != nil {
		return "", ses.unavailable(err)
	}
	if n.Customer != "" {
		if p.Action != store.ProposeRestart && p.Action != store.ProposeBackup {
			return "", fail(protocol.CodeForbidden, "a customer can only ask for server.restart, server.backup or job.run")
		}
		view := ses.view.Load()
		if ses.customer == "" {
			if ses.r.s.Portal == nil {
				return "", gone
			}
			if view, err = ses.r.s.customerView(ctx, n.Customer); err != nil {
				return "", gone // no such customer
			}
		}
		if view == nil {
			return "", gone
		}
		// The main program asks for the customer; a form, for who sent it.
		need := map[string]string{store.ProposeRestart: tenant.SecRestart, store.ProposeBackup: tenant.SecBackupMake}[p.Action]
		if ses.customer != "" && !ses.sender.Can(need) {
			return "", fail(protocol.CodeForbidden, "this collaborator was not given this right: "+need)
		}
		n.Service = p.Target
		if n.Target = view.ServerOf(inv, p.Target); n.Target == "" {
			return "", gone
		}
	}
	name, ok := targetName(inv, p.Action, n.Target)
	if !ok {
		return "", gone
	}
	return name, nil
}

// --- without a person -------------------------------------------------------------

func (s *Supervisor) canAct(action string) bool {
	return s.jobs != nil && (action == store.ProposeJob || s.Act != nil)
}

// startAuto puts an action allowed in advance in the queue.
func (s *Supervisor) startAuto(ctx context.Context, p store.Proposal, name string) store.Proposal {
	var err error
	if p.Action == store.ProposeJob {
		if err = s.StartProposed(ctx, p, "extension:"+p.Extension); err == nil {
			s.decide(ctx, &p, store.ProposalDone)
			return p
		}
	} else {
		err = s.queueAction(ctx, p, name, "extension:"+p.Extension)
	}
	if err != nil {
		s.note(p.Extension, "action non lancée : "+err.Error())
		s.decide(ctx, &p, store.ProposalFailed)
	}
	return p
}

func (s *Supervisor) queueAction(ctx context.Context, p store.Proposal, name, by string) error {
	kind := JobKindAction
	if p.Action == store.ProposeBackup {
		kind = JobKindBackup
	}
	_, _, err := s.jobs.Put(ctx, store.Job{Kind: kind, Subject: p.ID, By: by, Extension: p.Extension, Title: name, Needs: ConsolePerms([]string{proposable[p.Action].perm})})
	return err
}

// StartBackup puts in the queue a backup that a person approved.
func (s *Supervisor) StartBackup(ctx context.Context, p store.Proposal, by string) error {
	if s.jobs == nil || s.Act == nil {
		return errors.New("les sauvegardes ne sont pas disponibles")
	}
	inv, err := s.inventory(ctx)
	if err != nil {
		return err
	}
	name, ok := targetName(inv, p.Action, p.Target)
	if !ok {
		return errors.New("ce serveur n'est plus dans l'inventaire")
	}
	if err := s.Store.DecideProposal(ctx, p.ID, store.ProposalRunning, by, s.Now().UTC().Truncate(time.Millisecond)); err != nil {
		return err
	}
	if err = s.queueAction(ctx, p, name, by); err != nil {
		p.DecidedBy = by
		s.decide(ctx, &p, store.ProposalFailed)
	}
	return err
}

// StartProposed starts the long work of a proposal, for the person who
// approved it.
func (s *Supervisor) StartProposed(ctx context.Context, p store.Proposal, by string) error {
	id, name := p.Job()
	e, err := s.Store.ExtensionByID(ctx, id)
	if err != nil {
		return err
	}
	m, err := ManifestOf(e, e.Version)
	if err != nil {
		return err
	}
	d, ok := m.job(name)
	if p.Rule == "" && !MayPropose(e) || !ok || !MayWork(e) || s.jobs == nil {
		return errors.New("l'extension ne propose plus ce travail")
	}
	args := p.Args
	if args == "" {
		args = "null"
	}
	j, _, err := s.jobs.Put(ctx, newJob(e.ID, d, protocol.JobStartParams{Name: name, Key: p.Key, Args: json.RawMessage(args)}, ConsolePerms(e.Granted), by))
	if err == nil && p.Wait {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if err := s.Store.NoteProposalWork(c, p.ID, j.ID); err != nil { // started all the same: its end is then "unknown"
			s.Logf("extension %s : demande %s : %v", e.ID, p.ID, err)
		}
	}
	return err
}

// MayWork reports whether an extension runs and may do long works.
func MayWork(e store.Extension) bool {
	return e.Enabled && e.RevokedAt == nil && slices.Contains(e.Granted, PermJobs)
}

func (s *Supervisor) decide(ctx context.Context, p *store.Proposal, state string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	now := s.Now().UTC().Truncate(time.Millisecond)
	if err := s.Store.DecideProposal(ctx, p.ID, state, p.DecidedBy, now); err != nil {
		s.Logf("extension %s : demande %s : %v", p.Extension, p.ID, err)
	}
	p.State, p.DecidedAt = state, &now
	s.Decided(*p)
}

// Decided has the page of the customer who asked drawn again.
func (s *Supervisor) Decided(p store.Proposal) {
	if p.Customer != "" {
		s.stale.Store([2]string{p.Extension, p.Customer}, true)
	}
}

func (s *Supervisor) planAction(_ context.Context, j store.Job) ([]jobs.Step, error) {
	label, limit := proposable[store.ProposeRestart].label, time.Duration(0)
	if j.Kind == JobKindBackup {
		label, limit = proposable[store.ProposeBackup].label, store.BackupLimit
	}
	// A backup reserves its server, and must not keep the others waiting.
	return []jobs.Step{{Key: "action", Label: label, About: j.Title, Alone: limit > 0, Timeout: limit, Run: func(ctx context.Context, pr *jobs.Progress) error {
		return s.runAction(ctx, j.Subject, pr.Note)
	}}}, nil
}

// Outcome is how an action ended.
type Outcome struct {
	State           string // store.Proposal...
	Note            string // for the team
	Backup, Problem string // see store.Proposal
}

// runAction does an action allowed in advance, or a backup a person approved.
// What was allowed is read again: it may have waited behind others.
func (s *Supervisor) runAction(ctx context.Context, id string, note func(string)) error {
	p, err := s.Store.ProposalByID(ctx, id)
	if err != nil {
		return err
	}
	if p.Now(s.Now()) != store.ProposalRunning {
		return errors.New("cette demande est déjà close")
	}
	e, err := s.Store.ExtensionByID(ctx, p.Extension)
	approved := p.Auto && slices.Contains(e.Auto, p.Action) || !p.Auto && p.DecidedBy != ""
	if err == nil && (!MayPropose(e) || !approved || s.Act == nil) {
		err = errors.New("cette extension n'a plus le droit d'agir sans approbation")
	}
	if !slices.Contains(e.Auto, store.AllowRotate) {
		p.Keep = 0
	}
	out := Outcome{State: store.ProposalFailed}
	if err == nil {
		out, err = s.Act(ctx, p)
	}
	if err != nil {
		if out.State != store.ProposalUnknown {
			out.State = store.ProposalFailed
		}
		s.note(p.Extension, "action non faite : "+err.Error())
	} else if out.Note != "" {
		note(out.Note)
	}
	if out.Backup != "" || out.Problem != "" {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		if err := s.Store.NoteProposal(c, p.ID, out.Backup, out.Problem); err != nil {
			s.Logf("extension %s : demande %s : %v", p.Extension, p.ID, err)
		}
		cancel()
	}
	s.decide(ctx, &p, out.State)
	return err
}

// Automatic lists the actions an administrator can allow in advance to an
// extension, with their names.
func Automatic(e store.Extension) [][2]string {
	var out [][2]string
	for _, a := range []string{store.ProposeRestart, store.ProposeBackup, store.ProposeJob} {
		if slices.Contains(e.Granted, PermPropose) && (slices.Contains(e.Granted, proposable[a].perm) || a != store.ProposeJob && slices.Contains(e.Granted, PermEntries)) {
			out = append(out, [2]string{a, proposable[a].label})
			if a == store.ProposeBackup {
				out = append(out, [2]string{store.AllowRotate, "Supprimer pour de bon les plus anciennes sauvegardes qu'elle a faites, quand elle en demande une nouvelle"})
			}
		}
	}
	return out
}

// SetAuto chooses what an extension may have done without a person.
func (a *Admin) SetAuto(ctx context.Context, actor, id string, actions []string, perHour int) error {
	if len(actions) > 0 && (perHour < 1 || perHour > MaxAutoPerHour) {
		return fmt.Errorf("nombre d'actions par heure : de 1 à %d", MaxAutoPerHour)
	}
	detail := "aucune"
	if len(actions) > 0 {
		detail = fmt.Sprintf("%s, %d par heure au plus", strings.Join(actions, ", "), perHour)
	}
	return a.audited(ctx, actor, "auto", id, cut(detail, 300), func() error {
		_, err := change(ctx, a.Store, id, func(e *store.Extension) error {
			for _, x := range actions {
				if !slices.ContainsFunc(Automatic(*e), func(y [2]string) bool { return y[0] == x }) {
					return fmt.Errorf("action %q : cette extension ne peut pas la faire sans approbation", cut(x, 40))
				}
			}
			e.Auto, e.AutoPerHour = slices.Clone(actions), perHour
			return nil
		})
		return err
	})
}

func targetName(inv *core.Inventory, action, ref string) (string, bool) {
	if action == store.ProposeRestart || action == store.ProposeBackup {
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
	list, err := ses.r.s.Store.Proposals(ctx, ses.r.ext.ID, 3*proposalsRead)
	if err != nil {
		return nil, ses.unavailable(err)
	}
	out := protocol.Proposals{Proposals: []protocol.Proposal{}}
	for _, p := range list {
		if len(out.Proposals) < proposalsRead && (ses.customer == "" || p.Customer == ses.customer) {
			out.Proposals = append(out.Proposals, ses.proposalOf(p, ses.r.s.Now()))
		}
	}
	return out, nil
}

// proposalOf does not say who decided. A customer reads the name they know
// the target by.
func (ses *session) proposalOf(p store.Proposal, now time.Time) protocol.Proposal {
	out := protocol.Proposal{ID: p.ID, Action: p.Action, Target: p.Target, Reason: p.Reason, State: p.Now(now), CreatedAt: p.CreatedAt, ExpiresAt: p.ExpiresAt, DecidedAt: p.DecidedAt, Customer: p.Customer, Backup: p.Backup, Problem: p.Problem, Keep: p.Keep}
	if ses.customer != "" && p.Service != "" {
		out.Target = p.Service
	}
	return out
}

// MayPropose reports whether an extension is still allowed to: what one
// proposed before it was turned off or revoked cannot be approved.
func MayPropose(e store.Extension) bool {
	return e.Enabled && e.RevokedAt == nil && slices.Contains(e.Granted, PermPropose)
}
