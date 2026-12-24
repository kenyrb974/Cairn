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
)

// powerLabels names the states of a server's process.
var powerLabels = map[string]string{"running": "Allumé", "starting": "En démarrage", "stopping": "En arrêt", "offline": "Éteint"}

// restartErrorFR explains a restart error in French.
func restartErrorFR(err error) string {
	var se *httpx.StatusError
	switch {
	case errors.Is(err, action.ErrNoServer):
		return "Ce serveur n'est plus dans l'inventaire."
	case errors.Is(err, action.ErrSuspended):
		return "Ce serveur est suspendu : réactive d'abord le service."
	case errors.Is(err, core.ErrNoPower):
		return "Cairn n'a pas encore la clé qui permet de redémarrer les serveurs de ce panel."
	case errors.Is(err, action.ErrNotCapable):
		return "Cairn ne sait pas redémarrer les serveurs de cette source."
	case errors.Is(err, action.ErrNotSeen):
		return "Redémarrage demandé, mais pas encore visible. Un serveur peut mettre plusieurs minutes à s'arrêter : regarde-le sur le panel avant de recommencer."
	case errors.Is(err, action.ErrUnknownOutcome):
		return "Résultat inconnu : le panel n'a pas répondu et le redémarrage n'a pas été vu. Regarde le serveur sur le panel avant de recommencer."
	case errors.As(err, &se) && (se.Code == http.StatusUnauthorized || se.Code == http.StatusForbidden):
		return "Le panel refuse une clé de Cairn : vérifie la clé Application et la clé client de cette source."
	case errors.As(err, &se) && se.Code == http.StatusNotFound:
		return "Le panel ne trouve pas ce serveur : il a été supprimé, ou la clé client n'est pas celle d'un administrateur."
	case errors.As(err, &se) && se.Code == http.StatusConflict:
		return "Le panel refuse pour l'instant : serveur suspendu, en installation, en transfert ou en restauration, ou node en maintenance."
	}
	return actionErrorFR(err)
}

type restartPage struct {
	Ref     string
	Plan    *action.RestartPlan
	Problem string
	NoKey   bool
	Source  string
}

func (s *Server) planRestart(ctx context.Context, ref string) (*action.RestartPlan, error) {
	if s.Operator == nil {
		return nil, errNoOperator
	}
	inv, _, err := s.loadInventory(ctx)
	if err != nil {
		return nil, err
	}
	return action.NewRestart(ctx, inv, ref, s.Operator.Adapter)
}

func (s *Server) restartPlan(w http.ResponseWriter, r *http.Request) {
	ref := r.PathValue("ref")
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	srv, ok := ix.servers[ref]
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), actionTimeout)
	defer cancel()
	d := restartPage{Ref: ref, Source: srv.Ref.Instance}
	status := http.StatusOK
	p, err := s.planRestart(ctx, ref)
	if err != nil {
		d.Problem, d.NoKey, status = restartErrorFR(err), errors.Is(err, core.ErrNoPower), http.StatusConflict
	}
	d.Plan = p
	s.render(w, r, status, "restart", view{Title: "Redémarrer un serveur", Nav: "servers", Snapshot: snap,
		Crumbs: []crumb{{"Serveurs des clients", "/infra/serveurs"}, {firstNonEmpty(srv.Name, ref), "/infra/serveurs/" + url.PathEscape(ref)}}, Data: d})
}

// runRestart reads the panel again, then restarts.
func (s *Server) runRestart(ctx context.Context, ref, actor, confirm string) error {
	if !s.actionLock().TryLock() {
		return errBusy
	}
	defer s.actionLock().Unlock()
	p, err := s.planRestart(ctx, ref)
	if err != nil {
		return err
	}
	runner := &action.RestartRunner{Watch: s.RestartWatch, Every: min(3*time.Second, s.RestartWatch/10), Runner: action.Runner{
		Store: s.Store, Actor: actor, Out: io.Discard, Now: func() time.Time { return s.Now().UTC() },
		Confirm: func(_, expected string) bool { return strings.TrimSpace(confirm) == expected },
	}}
	err = runner.Run(ctx, p)
	if err != nil && !errors.Is(err, action.ErrAborted) && !errors.Is(err, action.ErrNotSeen) {
		s.background(func() {
			s.Alerts.ActionFailed(context.WithoutCancel(ctx), actor, string(action.Restart), ref, restartErrorFR(err))
		})
	}
	return err
}

func (s *Server) restartRun(w http.ResponseWriter, r *http.Request) {
	ref := r.PathValue("ref")
	ctx, cancel := s.detached(r)
	defer cancel()
	page := "/infra/serveurs/" + url.PathEscape(ref)
	err := s.runRestart(ctx, ref, viewerOf(r).Name(), r.PostFormValue("confirm"))
	switch {
	case err == nil:
		s.notify(r, &flash{Tone: "ok", Title: "Redémarrage vérifié : le serveur est reparti."})
	case errors.Is(err, action.ErrNotSeen), errors.Is(err, action.ErrUnknownOutcome):
		s.notify(r, &flash{Tone: "warn", Title: restartErrorFR(err)})
	default:
		s.notify(r, &flash{Tone: "error", Title: restartErrorFR(err)})
		if errors.Is(err, action.ErrAborted) {
			page += "/redemarrer"
		}
	}
	http.Redirect(w, r, page, http.StatusSeeOther)
}
