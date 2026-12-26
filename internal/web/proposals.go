package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/kenyrb974/cairn/internal/action"
	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/store"
)

// Actions proposed by extensions. Approving is running the ordinary action
// from its ordinary page: same rights, plan read again, identifier typed,
// audit log. The proposal only leads there.

const (
	proposalsPath  = "/demandes"
	proposalsShown = 200
	proposalField  = "demande"
	proposalsDesc  = "Ce que tes extensions te proposent de faire. Rien ne se fait sans ton accord."
)

var proposalActions = map[string]struct {
	label, perm string
	page        func(ref string) string
}{
	store.ProposeSuspend:   {"Suspendre le service", store.PermCustomers, func(ref string) string { return "/facturation/services/" + ref + "/suspendre" }},
	store.ProposeUnsuspend: {"Réactiver le service", store.PermCustomers, func(ref string) string { return "/facturation/services/" + ref + "/reactiver" }},
	store.ProposeRestart:   {"Redémarrer le serveur", store.PermInfra, func(ref string) string { return "/infra/serveurs/" + ref + "/redemarrer" }},
}

var proposalOps = map[action.Op]string{action.Suspend: store.ProposeSuspend, action.Unsuspend: store.ProposeUnsuspend}

type proposalRow struct {
	store.Proposal
	From   string // name of the extension
	Label  string
	Name   string // of the target, "" when it is gone
	State  string
	Review string // page of the action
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
		if !ok || !v.CanWrite(a.perm) {
			continue
		}
		e := from[p.Extension]
		row := proposalRow{Proposal: p, From: p.Extension, Label: a.label, State: p.Now(s.Now()),
			Review: a.page(url.PathEscape(p.Target)) + "?" + proposalField + "=" + url.QueryEscape(p.ID)}
		if m, err := extension.ManifestOf(e, e.Version); err == nil {
			row.From = m.Name
		}
		if row.State == store.ProposalOpen && !extension.MayPropose(e) {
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
func (s *Server) settle(ctx context.Context, p *proposalRow, by string, done bool) {
	if p == nil {
		return
	}
	state := store.ProposalDone
	if !done {
		state = store.ProposalFailed
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if st, ok := s.proposalStore(); ok {
		if err := st.DecideProposal(ctx, p.ID, state, by, s.Now().UTC()); err != nil {
			s.Logf("web: demande %s : %v", p.ID, err)
		}
	}
	s.auditEvent(ctx, by, "proposal.approve", p.Target, store.StepDone, p.Extension+", "+p.Action)
}

func (s *Server) proposalRefuse(w http.ResponseWriter, r *http.Request) {
	st, ok := s.proposalStore()
	if !ok {
		s.notFound(w, r)
		return
	}
	p, err := st.ProposalByID(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v := viewerOf(r)
	if a, ok := proposalActions[p.Action]; !ok || !v.CanWrite(a.perm) {
		s.notFound(w, r) // as if it did not exist
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	err = store.ErrConflict
	if p.Now(s.Now()) == store.ProposalOpen {
		err = s.audited(ctx, v.Name(), "proposal.refuse", p.Target, p.Extension+", "+p.Action, func() error {
			return st.DecideProposal(ctx, p.ID, store.ProposalRefused, v.Name(), s.Now().UTC())
		})
	}
	switch {
	case errors.Is(err, store.ErrConflict):
		s.notify(r, &flash{Tone: "warn", Title: errProposalGone.Error()})
	case err != nil:
		s.fail(w, r, err)
		return
	default:
		s.notify(r, &flash{Tone: "ok", Title: "Demande refusée. L'extension ne pourra pas la refaire avant demain."})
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
