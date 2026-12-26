package portal

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/kenyrb974/cairn/internal/tenant"
)

// Actions of a customer. The portal has no way to act: it leaves the action
// in the database, where the console checks it again and does it.

type actionState struct {
	Offered bool // this access may restart it now
	Busy    bool
	Last    *flash
	At      time.Time
}

var errNotOffered = errors.New(tenant.RestartRefused)

// restartOf: nil when this access never restarts anything.
func (s *Server) restartOf(ctx context.Context, set tenant.Settings, a tenant.Access, sv tenant.Service) *actionState {
	if !set.Restart || !a.Can(tenant.SecRestart) || sv.Server == nil {
		return nil
	}
	list, err := s.Store.ActionsOf(ctx, a.Customer)
	if err != nil {
		s.Logf("portal: actions (are the rights of deploy/mongo-portal.js up to date?): %v", err)
		return nil
	}
	st := &actionState{Offered: sv.CanRestart()}
	for _, e := range list {
		if e.Service != sv.ID || e.Form != tenant.ActionRestart {
			continue
		}
		st.At = e.CreatedAt
		if st.Busy = !e.Over(s.Now()); !st.Busy {
			st.Last = actionResult(e)
		}
		break
	}
	return st
}

func actionResult(e tenant.Entry) *flash {
	switch {
	case e.Message == "": // stopped on the way, or nobody took it
		return &flash{Tone: "warn", Text: m("Cette demande n'a pas pu être suivie jusqu'au bout. Regardez l'état de votre serveur avant de recommencer.")}
	case e.State != tenant.EntryDone:
		return &flash{Tone: "bad", Text: m(e.Message)}
	case e.Message == tenant.RestartNotSeen, e.Message == tenant.RestartStopped:
		return &flash{Tone: "warn", Text: m(e.Message)}
	}
	return &flash{Tone: "ok", Text: m(e.Message)}
}

// sendRestart leaves a restart to the console. The status is 0 when it was
// left; otherwise err is for the customer.
func (s *Server) sendRestart(r *http.Request, set tenant.Settings, a tenant.Access, sv tenant.Service, by string) (tenant.Entry, int, error) {
	ctx, now := r.Context(), s.Now().UTC().Truncate(time.Millisecond)
	if !set.Restart || !sv.CanRestart() {
		return tenant.Entry{}, http.StatusConflict, errNotOffered
	}
	e := tenant.Entry{ID: tenant.NewID(), Customer: a.Customer, Form: tenant.ActionRestart, Lang: s.langOf(r), Account: a.Account, Access: a.ID, Service: sv.ID,
		State: tenant.EntryWaiting, CreatedAt: now, ExpiresAt: now.Add(tenant.EntryTTL)}
	day, err := s.Store.ActionsOf(ctx, a.Customer)
	if err == nil {
		if err := tenant.MayRestart(day, "", sv.ID, now); err != nil {
			return e, http.StatusTooManyRequests, err
		}
		err = s.audited(r, a.Account, "client.restart", a.Customer, "service "+sv.Name+by, func(ctx context.Context) error { return s.Store.SendEntry(ctx, e) })
	}
	if err != nil {
		s.Logf("portal: restart (are the rights of deploy/mongo-portal.js up to date?): %v", err)
		return e, http.StatusServiceUnavailable, errEntries
	}
	return e, 0, nil
}

func (s *Server) serviceRestart(w http.ResponseWriter, r *http.Request, v *visit) {
	if v.view != nil {
		if sv, ok := v.view.Service(r.PathValue("id")); ok {
			page := "/services/" + url.PathEscape(sv.ID)
			if !v.access.Can(tenant.SecServices) {
				page = "/"
			}
			if r.PostFormValue("confirmation") != "oui" {
				s.redirect(w, r, v, page, &flash{Tone: "bad", Text: m("Cochez la case pour donner votre accord")})
				return
			}
			e, code, err := s.sendRestart(r, v.set, v.access, sv, "")
			if code != 0 {
				s.redirect(w, r, v, page, &flash{Tone: "bad", Text: m(err.Error())})
				return
			}
			s.waitEntry(r.Context(), e)
			s.redirect(w, r, v, page, nil)
			return
		}
	}
	s.render(w, r, http.StatusNotFound, "error", v, page{Title: "Page introuvable", Nav: "services", Data: "Ce service n'existe pas, ou n'est pas compris dans votre accès."})
}
