package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/action"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/store"
)

// powerLabels names the states of a server's process.
var powerLabels = map[string]string{"running": "Allumé", "starting": "En démarrage", "stopping": "En arrêt", "offline": "Éteint"}

// restartErrorFR explains a restart error in French.
func restartErrorFR(err error) string {
	var se *httpx.StatusError
	var no *core.Refusal
	switch {
	case errors.Is(err, action.ErrNoServer):
		return "Ce serveur n'est plus dans l'inventaire."
	case errors.Is(err, action.ErrSuspended):
		return "Ce serveur est suspendu : réactive d'abord le service."
	case errors.Is(err, action.ErrInstalling):
		return "Le panel installe ce serveur : attends qu'il ait fini."
	case errors.Is(err, core.ErrNoPower):
		return "Cairn n'a pas encore la clé qui permet de redémarrer les serveurs de ce panel."
	case errors.Is(err, action.ErrNotCapable):
		return "Cairn ne sait pas redémarrer les serveurs de cette source."
	case errors.Is(err, action.ErrNotSeen):
		return "Redémarrage demandé, mais pas encore visible. Un serveur peut mettre plusieurs minutes à s'arrêter : regarde-le sur le panel avant de recommencer."
	case errors.Is(err, action.ErrDown):
		return "Le serveur s'est arrêté et n'est pas reparti pour l'instant : sa console, sur le panel, dit pourquoi."
	case errors.Is(err, action.ErrStopped):
		return "Le serveur a redémarré, puis s'est arrêté tout seul : sa console, sur le panel, dit pourquoi."
	case errors.As(err, &no):
		return "Le système du serveur a refusé, rien n'a été fait : " + no.Reason
	case errors.Is(err, action.ErrUnknownOutcome):
		return "Résultat inconnu : le panel n'a pas répondu et le redémarrage n'a pas été vu. Regarde le serveur sur le panel avant de recommencer."
	case errors.As(err, &se) && (se.Code == http.StatusUnauthorized || se.Code == http.StatusForbidden):
		return "Le panel refuse une clé de Cairn : vérifie la clé Application et la clé client de cette source."
	case errors.As(err, &se) && se.Code == http.StatusNotFound:
		return "Le panel ne trouve pas ce serveur : il a été supprimé, ou la clé client n'est pas celle d'un administrateur."
	case errors.As(err, &se) && se.Code == http.StatusConflict:
		return "Le panel refuse pour l'instant : serveur suspendu, en installation, en transfert ou en restauration, ou node en maintenance."
	}
	if core.Unreachable(err) {
		return "Le système de ce serveur ne répond pas : attends qu'il soit revenu, puis recommence."
	}
	return actionErrorFR(err)
}

// unsure: the order was sent, and Cairn did not see a server that stays up.
func unsure(err error) bool {
	return errors.Is(err, action.ErrNotSeen) || errors.Is(err, action.ErrDown) || errors.Is(err, action.ErrStopped) || errors.Is(err, action.ErrUnknownOutcome)
}

// restartOutcome is what to tell the extension that asked, and its customer.
func restartOutcome(err error) string {
	switch {
	case err == nil:
		return store.ProposalDone
	case unsure(err):
		return store.ProposalUnknown
	}
	return store.ProposalFailed
}

type restartPage struct {
	Ref      string
	Plan     *action.RestartPlan
	Problem  string
	NoKey    bool
	Source   string
	Back     string
	VPS      bool
	Proposal *proposalRow
}

func (s *Server) planRestart(ctx context.Context, ref string) (*action.RestartPlan, error) {
	if s.Operator == nil {
		return nil, errNoOperator
	}
	inv, _, err := s.loadInventory(ctx)
	if err != nil {
		return nil, err
	}
	return action.NewRestart(ctx, inv, ref, s.adapter)
}

func (s *Server) restartPlan(w http.ResponseWriter, r *http.Request) {
	ref := r.PathValue("ref")
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	srv, ok := ix.servers[ref]
	back, crumbs := "/infra/serveurs/"+url.PathEscape(ref), []crumb{{"Serveurs des clients", "/infra/serveurs"}}
	vm, isVPS := ix.inv.VPS(ref)
	if isVPS {
		srv, ok = core.Server{Ref: vm.Ref, Name: vm.Name}, true
		back, crumbs = "/infra/nodes/"+url.PathEscape(ref), []crumb{{"Machines", "/infra/nodes"}}
	}
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), actionTimeout)
	defer cancel()
	d := restartPage{Ref: ref, Source: srv.Ref.Instance, Back: back, VPS: isVPS}
	status := http.StatusOK
	var err error
	if d.Proposal, err = s.proposal(r, r.URL.Query().Get(proposalField), store.ProposeRestart, ref); err != nil {
		s.notify(r, &flash{Tone: "warn", Title: errProposalGone.Error()})
		http.Redirect(w, r, proposalsPath, http.StatusSeeOther)
		return
	}
	pctx, stop := context.WithTimeout(ctx, readTimeout)
	defer stop()
	p, err := s.planRestart(pctx, ref)
	if err != nil {
		d.Problem, d.NoKey, status = restartErrorFR(err), errors.Is(err, core.ErrNoPower), http.StatusConflict
	}
	d.Plan = p
	s.render(w, r, status, "restart", view{Title: "Redémarrer un serveur", Nav: "servers", Snapshot: snap,
		Crumbs: append(crumbs, crumb{firstNonEmpty(srv.Name, ref), back}), Data: d})
}

// runRestart reads the panel again, then restarts. tried: the person
// confirmed, so it was not given up before the order.
func (s *Server) runRestart(ctx context.Context, ref, actor, confirm string) (tried bool, err error) {
	if !s.actionLock().TryLock() {
		return false, errBusy
	}
	defer s.actionLock().Unlock()
	return s.restartNow(ctx, ref, actor, func(id string) bool { return strings.TrimSpace(confirm) == id })
}

// restartNow is runRestart for who already holds actionLock.
func (s *Server) restartNow(ctx context.Context, ref, actor string, confirm func(id string) bool) (tried bool, err error) {
	p, err := s.planRestart(ctx, ref)
	if err != nil {
		return false, err
	}
	runner := &action.RestartRunner{Watch: s.RestartWatch, Settle: s.RestartSettle, Every: min(3*time.Second, s.RestartWatch/10), Runner: action.Runner{
		Store: s.Store, Actor: actor, Out: io.Discard, Now: func() time.Time { return s.Now().UTC() }, Take: s.take(),
		Confirm: func(_, expected string) bool {
			tried = confirm(expected)
			return tried
		},
	}}
	err = runner.Run(ctx, p)
	if err != nil && !errors.Is(err, action.ErrAborted) && !errors.Is(err, action.ErrNotSeen) && !errors.Is(err, action.ErrDown) && !errors.Is(err, action.ErrStopped) && !errors.Is(err, action.ErrInUse) {
		s.background(func() {
			s.Alerts.ActionFailed(context.WithoutCancel(ctx), actor, string(action.Restart), ref, restartErrorFR(err))
		})
	}
	return tried, err
}

func (s *Server) restartRun(w http.ResponseWriter, r *http.Request) {
	ref := r.PathValue("ref")
	ctx, cancel := s.detached(r)
	defer cancel()
	page, form := "/infra/serveurs/"+url.PathEscape(ref), "/infra/serveurs/"+url.PathEscape(ref)+"/redemarrer"
	if inv, _, err := s.loadInventory(ctx); err == nil && inv != nil {
		if _, ok := inv.VPS(ref); ok {
			page = "/infra/nodes/" + url.PathEscape(ref)
		}
	}
	by := viewerOf(r).Name()
	prop, err := s.proposal(r, r.PostFormValue(proposalField), store.ProposeRestart, ref)
	if err != nil {
		s.notify(r, &flash{Tone: "warn", Title: errProposalGone.Error()})
		http.Redirect(w, r, proposalsPath, http.StatusSeeOther)
		return
	}
	tried, err := s.runRestart(ctx, ref, by, r.PostFormValue("confirm"))
	if tried && !errors.Is(err, action.ErrInUse) { // else it can be tried again
		s.settle(ctx, prop, by, restartOutcome(err))
	}
	switch {
	case err == nil:
		s.notify(r, &flash{Tone: "ok", Title: "Redémarrage vérifié : le serveur est reparti."})
	case unsure(err):
		s.notify(r, &flash{Tone: "warn", Title: restartErrorFR(err)})
	default:
		s.notify(r, &flash{Tone: "error", Title: restartErrorFR(err)})
		if errors.Is(err, action.ErrAborted) {
			page = form + prop.query()
		}
	}
	http.Redirect(w, r, page, http.StatusSeeOther)
}
