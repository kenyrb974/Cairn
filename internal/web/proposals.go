package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/action"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// Actions proposed by extensions and automations. Approving is running the ordinary action
// from its ordinary page: same rights, plan read again, identifier typed,
// audit log. The proposal only leads there. A long work of the extension
// itself touches nothing of Cairn, and a backup changes nothing on its
// server: they are approved from the list.

const (
	proposalsPath  = "/demandes"
	proposalsShown = 200
	proposalField  = "demande"
	proposalsDesc  = "Ce que tes extensions et tes automatisations te proposent de faire. Rien ne se fait sans un accord, donné ici ou d'avance par un administrateur."
)

var proposalActions = map[string]struct {
	label, perm string
	page        func(ref string) string // nil: approved from the list
}{
	store.ProposeSuspend:   {"Suspendre le service", store.PermCustomers, func(ref string) string { return "/facturation/services/" + ref + "/suspendre" }},
	store.ProposeUnsuspend: {"Réactiver le service", store.PermCustomers, func(ref string) string { return "/facturation/services/" + ref + "/reactiver" }},
	store.ProposeRestart:   {"Redémarrer le serveur", store.PermInfra, func(ref string) string { return "/infra/serveurs/" + ref + "/redemarrer" }},
	store.ProposeBackup:    {"Sauvegarder le serveur", store.PermInfra, nil},
	store.ProposeJob:       {"Lancer un travail de l'extension", "", nil},
}

var proposalOps = map[action.Op]string{action.Suspend: store.ProposeSuspend, action.Unsuspend: store.ProposeUnsuspend}

type proposalRow struct {
	store.Proposal
	From   string // name of the extension
	Label  string
	Name   string // of the target, "" when it is gone
	State  string
	Review string // page of the action, "" to approve it from the list
	Client string // name of the customer who asked
}

func (s *Server) proposalStore() (store.ExtensionStore, bool) {
	if s.Extensions == nil {
		return nil, false
	}
	return s.Extensions.Store, true
}

// proposals lists what this account may decide: waiting, then the rest.
// What an extension asked before it was turned off is not shown as waiting.
func (s *Server) proposals(ctx context.Context, v *viewer) (open, past []proposalRow, err error) {
	st, ok := s.proposalStore()
	if !ok || v == nil || v.Anonymous || !v.CanWrite(store.PermCustomers) && !v.CanWrite(store.PermInfra) {
		return nil, nil, nil
	}
	list, err := st.Proposals(ctx, "", proposalsShown)
	if err != nil || len(list) == 0 {
		return nil, nil, err
	}
	exts, err := st.Extensions(ctx)
	if err != nil {
		return nil, nil, err
	}
	from := map[string]store.Extension{}
	for _, e := range exts {
		from[e.ID] = e
	}
	for _, p := range list {
		a, ok := proposalActions[p.Action]
		ext, _ := p.Job()
		e := from[ext]
		if !ok || !mayDecide(v, p, e) {
			continue
		}
		row := proposalRow{Proposal: p, From: p.Extension, Label: a.label, State: p.Now(s.Now())}
		if p.Rule != "" {
			row.From = p.RuleName
		}
		if v.CanRead(store.PermCustomers) {
			row.Client = p.Customer
		}
		if a.page != nil {
			row.Review = a.page(url.PathEscape(p.Target)) + "?" + proposalField + "=" + url.QueryEscape(p.ID)
		}
		if m, err := extension.ManifestOf(e, e.Version); err == nil && p.Rule == "" {
			row.From = m.Name
		}
		if row.State == store.ProposalOpen && !stillAsked(p, e) {
			row.State = store.ProposalExpired
		}
		if row.State == store.ProposalOpen {
			open = append(open, row)
		} else {
			past = append(past, row)
		}
	}
	return open, past, nil
}

// stillAsked: what an extension proposed before it was turned off cannot be
// approved, nor a work it does not do any more.
func stillAsked(p store.Proposal, e store.Extension) bool {
	if p.Rule == "" {
		return extension.MayPropose(e)
	}
	return p.Action != store.ProposeJob || extension.MayWork(e)
}

// mayDecide: who could do the action themselves. For a work of the
// extension, who may send its forms.
func mayDecide(v *viewer, p store.Proposal, e store.Extension) bool {
	a, ok := proposalActions[p.Action]
	if slices.ContainsFunc(p.Needs, func(x string) bool { return !v.CanRead(x) }) {
		return false
	}
	if p.Action == store.ProposeJob {
		return maySend(v, extension.Screen{Needs: extension.ConsolePerms(e.Granted)})
	}
	return ok && v.CanWrite(a.perm)
}

type proposalsData struct{ Open, Past []proposalRow }

func (s *Server) proposalsPage(w http.ResponseWriter, r *http.Request) {
	v := viewerOf(r)
	if !v.CanWrite(store.PermCustomers) && !v.CanWrite(store.PermInfra) {
		s.forbidden(w, r, store.Write(store.PermCustomers))
		return
	}
	open, past, err := s.proposals(r.Context(), v)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	for _, l := range [][]proposalRow{open, past} {
		for i, p := range l {
			if svc, ok := ix.services[p.Target]; ok {
				l[i].Name = firstNonEmpty(svc.Name, p.Target)
			} else if srv, ok := ix.servers[p.Target]; ok {
				l[i].Name = firstNonEmpty(srv.Name, p.Target)
			} else if p.Action == store.ProposeJob {
				l[i].Name = p.Title
			}
			if c, ok := ix.customers[p.Client]; ok {
				l[i].Client = firstNonEmpty(c.Name, c.Email, p.Client)
			}
		}
	}
	s.render(w, r, http.StatusOK, "proposals", view{Title: "Demandes à approuver", Nav: "proposals", Snapshot: snap, Data: proposalsData{open, past},
		Desc: proposalsDesc})
}

var errProposalGone = errors.New("Cette demande n'attend plus de réponse : quelqu'un a déjà décidé, ou elle est trop ancienne.")

// proposal finds the open proposal a request names, for this very action;
// nil when it names none.
func (s *Server) proposal(r *http.Request, id, act, target string) (*proposalRow, error) {
	if id == "" {
		return nil, nil
	}
	open, _, err := s.proposals(r.Context(), viewerOf(r))
	if err != nil {
		return nil, err
	}
	for _, p := range open {
		if p.ID == id && p.Action == act && p.Target == target {
			return &p, nil
		}
	}
	return nil, errProposalGone
}

// settle notes what became of a proposal once its action was run.
func (s *Server) settle(ctx context.Context, p *proposalRow, by, state string) {
	if p == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if st, ok := s.proposalStore(); ok {
		if err := st.DecideProposal(ctx, p.ID, state, by, s.Now().UTC()); err != nil {
			s.Logf("web: demande %s : %v", p.ID, err)
		}
	}
	s.proposalDecided(p.Proposal)
	s.auditEvent(ctx, by, "proposal.approve", p.Target, store.StepDone, askedBy(p.Proposal)+", "+p.Action)
}

func askedBy(p store.Proposal) string {
	if p.Rule != "" {
		return ruleActor(p.Rule)
	}
	return p.Extension
}

// proposalDecided tells the customer who asked, on their page, and the
// automation that waits for the answer.
func (s *Server) proposalDecided(p store.Proposal) {
	if p.Rule != "" && s.Automations != nil {
		s.Automations.Wake()
		return
	}
	if s.Running != nil {
		s.Running.Decided(p)
	}
}

// actFor does an action an administrator allowed in advance, or a backup
// someone approved. The queue holds actionLock, but not for a backup.
func (s *Server) actFor(ctx context.Context, p store.Proposal) (out extension.Outcome, err error) {
	switch p.Action {
	case store.ProposeRestart:
	case store.ProposeBackup:
		return s.backupFor(ctx, p)
	default:
		return out, errors.New("action inconnue")
	}
	_, err = s.restartNow(ctx, p.Target, "extension:"+p.Extension, func(string) bool { return true })
	out.State = restartOutcome(err)
	switch out.State {
	case store.ProposalUnknown:
		out.Note = restartErrorFR(err)
		return out, nil
	case store.ProposalFailed:
		return out, errors.New(restartErrorFR(err))
	}
	out.Note = "Redémarrage vérifié : le serveur est reparti."
	return out, nil
}

func askedActor(p store.Proposal) string {
	if p.Rule != "" {
		return ruleActor(p.Rule)
	}
	return "extension:" + p.Extension
}

// backupFor makes a new backup, as when a customer asks for one. What
// prevented it is told to the extension, which may try later or tell its
// customer.
func (s *Server) backupFor(ctx context.Context, p store.Proposal) (out extension.Outcome, err error) {
	by := askedActor(p)
	if p.DecidedBy != "" {
		by = p.DecidedBy
	}
	inv, _, err := s.loadInventory(ctx)
	if err != nil {
		return out, err
	}
	removed := ""
	place, err := s.vault(ctx, inv, p.Target)
	if err == nil {
		run := action.BackupRunner{Server: p.Target, Place: place, Runner: action.Runner{Store: s.Store, Actor: by, Now: func() time.Time { return s.Now().UTC() }, Take: s.take()}}
		var gone int
		var left error
		var mine []string
		if p.Keep > 0 {
			if mine, err = s.Extensions.Store.ProposedBackups(ctx, p.Extension, p.Target, p.Customer); err != nil {
				return out, err
			}
		}
		out.Backup, gone, left, err = run.Rotate(ctx, truncate(firstNonEmpty(p.RuleName, p.Title, p.Extension), 100)+" "+s.Now().In(s.Loc).Format("02/01/2006 15:04"), mine, p.Keep)
		if gone > 0 {
			removed = fmt.Sprintf(" Anciennes supprimées : %d.", gone)
		}
		if left != nil && p.Keep > 0 {
			s.Logf("web: anciennes sauvegardes de %s : %v", p.Target, left)
			removed += " Une ancienne n'a pas pu être supprimée."
		}
	}
	switch {
	case err == nil:
		out.State, out.Note = store.ProposalDone, "Sauvegarde terminée."+removed
		return out, nil
	case errors.Is(err, action.ErrFull):
		out.Problem = protocol.ProblemFull
	case errors.Is(err, action.ErrInUse), errors.Is(err, action.ErrBusyServer), errors.Is(err, action.ErrTooSoon):
		out.Problem = protocol.ProblemBusy
	case errors.Is(err, errNotMovable), errors.Is(err, core.ErrNoPower):
		out.Problem = protocol.ProblemUnsupported
	}
	out.State = store.ProposalFailed
	if errors.Is(err, action.ErrUnknownOutcome) {
		out.State = store.ProposalUnknown
	}
	err = errors.New(backupErrorFR(err) + removed)
	if (out.Problem == "" || p.Rule != "") && ctx.Err() == nil { // no extension is there to read the problem
		s.Alerts.ActionFailed(ctx, by, string(action.MakeBackup), p.Target, err.Error())
	}
	return out, err
}

// openProposal reads the one a form names. It answers itself when nil.
func (s *Server) openProposal(w http.ResponseWriter, r *http.Request) *store.Proposal {
	st, ok := s.proposalStore()
	if !ok {
		s.notFound(w, r)
		return nil
	}
	p, err := st.ProposalByID(r.Context(), r.PathValue("id"))
	var e store.Extension
	if err == nil {
		if ext, _ := p.Job(); ext != "" {
			e, err = st.ExtensionByID(r.Context(), ext)
		}
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, r, err)
		return nil
	}
	if err != nil || !mayDecide(viewerOf(r), p, e) {
		s.notFound(w, r) // as if it did not exist
		return nil
	}
	if p.Now(s.Now()) != store.ProposalOpen || !stillAsked(p, e) {
		s.notify(r, &flash{Tone: "warn", Title: errProposalGone.Error()})
		http.Redirect(w, r, proposalsPath, http.StatusSeeOther)
		return nil
	}
	return &p
}

// proposalApprove starts what has no page of its own: the long work an
// extension proposed, or a backup.
func (s *Server) proposalApprove(w http.ResponseWriter, r *http.Request) {
	p := s.openProposal(w, r)
	if p == nil {
		return
	}
	if p.Action != store.ProposeJob && p.Action != store.ProposeBackup || s.Running == nil || p.Rule != "" && s.Jobs == nil {
		s.notFound(w, r) // the others have their own page
		return
	}
	by := viewerOf(r).Name()
	ctx, cancel := s.detached(r)
	defer cancel()
	started := "Demande approuvée : le travail est dans les opérations."
	// Taken first, so that two people do not both start it.
	err := s.audited(ctx, by, "proposal.approve", p.Target, askedBy(*p)+", "+p.Action, func() error {
		if p.Action == store.ProposeBackup {
			started = "Demande approuvée : la sauvegarde est dans les opérations."
			if p.Rule != "" {
				return s.startRuleBackup(ctx, *p, by)
			}
			return s.Running.StartBackup(ctx, *p, by)
		}
		decide := func(state string) error {
			return s.Extensions.Store.DecideProposal(ctx, p.ID, state, by, s.Now().UTC())
		}
		if err := decide(store.ProposalRunning); err != nil {
			return err
		}
		if err := s.Running.StartProposed(ctx, *p, by); err != nil {
			return errors.Join(err, decide(store.ProposalFailed))
		}
		return decide(store.ProposalDone) // said, as for an automation: its result is in the operations
	})
	s.proposalDecided(*p)
	switch {
	case errors.Is(err, store.ErrConflict):
		s.notify(r, &flash{Tone: "warn", Title: errProposalGone.Error()})
	case err != nil:
		s.Logf("web: demande %s : %v", p.ID, err)
		s.notify(r, &flash{Tone: "error", Title: "Demande approuvée, mais le travail n'a pas pu être lancé."})
	default:
		s.notify(r, &flash{Tone: "ok", Title: started})
	}
	http.Redirect(w, r, proposalsPath, http.StatusSeeOther)
}

func (s *Server) proposalRefuse(w http.ResponseWriter, r *http.Request) {
	p := s.openProposal(w, r)
	if p == nil {
		return
	}
	by := viewerOf(r).Name()
	ctx, cancel := s.detached(r)
	defer cancel()
	err := s.audited(ctx, by, "proposal.refuse", p.Target, askedBy(*p)+", "+p.Action, func() error {
		return s.Extensions.Store.DecideProposal(ctx, p.ID, store.ProposalRefused, by, s.Now().UTC())
	})
	s.proposalDecided(*p)
	switch {
	case errors.Is(err, store.ErrConflict):
		s.notify(r, &flash{Tone: "warn", Title: errProposalGone.Error()})
	case err != nil:
		s.fail(w, r, err)
		return
	default:
		s.notify(r, &flash{Tone: "ok", Title: "Demande refusée. Elle ne pourra pas être refaite avant demain."})
	}
	http.Redirect(w, r, proposalsPath, http.StatusSeeOther)
}

// query keeps a proposal in the address of a page of its action.
func (p *proposalRow) query() string {
	if p == nil {
		return ""
	}
	return "?" + proposalField + "=" + url.QueryEscape(p.ID)
}
