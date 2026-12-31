package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/transfer"
)

// What the customers ask for in the portal: a person starts the copy, or
// refuses.

// requestRow is a request that waits for the staff.
type requestRow struct {
	tenant.Request
	Client string
	Target string // the server surely linked to their service, or ""
	Silent bool   // there is one, whose system did not answer the last reading
}

func (s *Server) canAnswer() bool {
	_, ok := s.portalStore()
	_, keeps := s.Store.(store.TransferStore)
	return ok && keeps && s.Jobs != nil && s.PortalBox != nil && s.canImport()
}

func (s *Server) requestRow(inv *core.Inventory, q tenant.Request) requestRow {
	row := requestRow{Request: q, Client: q.Customer}
	if inv == nil {
		return row
	}
	for _, c := range inv.Customers {
		if c.Ref.String() == q.Customer {
			row.Client = firstNonEmpty(c.Name, c.Email, q.Customer)
		}
	}
	for _, l := range inv.Links {
		if l.Safe() && l.Service.String() == q.Service {
			row.Target = l.Server.String()
		}
	}
	row.Silent = row.Target == "" && slices.ContainsFunc(inv.Known().Links, func(l core.Link) bool { return l.Safe() && l.Service.String() == q.Service })
	return row
}

// waitingRequests lists the oldest first: the first to answer.
func (s *Server) waitingRequests(ctx context.Context, inv *core.Inventory) ([]requestRow, error) {
	ts, ok := s.portalStore()
	if !ok || !s.canAnswer() {
		return nil, nil
	}
	list, err := ts.ClientRequests(ctx, 500)
	if err != nil {
		return nil, err
	}
	var out []requestRow
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].Waiting(s.Now()) {
			out = append(out, s.requestRow(inv, list[i]))
		}
	}
	return out, nil
}

// askedFor finds the request a form is about, nil without one. false: the
// answer is already written.
func (s *Server) askedFor(w http.ResponseWriter, r *http.Request, inv *core.Inventory) (*requestRow, bool) {
	id := r.FormValue("demande")
	if id == "" {
		return nil, true
	}
	q, ok := s.waitingRequest(w, r, id)
	if !ok {
		return nil, false
	}
	row := s.requestRow(inv, q)
	return &row, true
}

func (s *Server) waitingRequest(w http.ResponseWriter, r *http.Request, id string) (tenant.Request, bool) {
	ts, ok := s.portalStore()
	if !ok || !s.canAnswer() {
		s.notFound(w, r)
		return tenant.Request{}, false
	}
	q, err := ts.ClientRequest(r.Context(), id)
	switch {
	case errors.Is(err, store.ErrNotFound), err == nil && !q.Waiting(s.Now()):
		s.notFound(w, r) // cancelled, or answered by someone else
		return q, false
	case err != nil:
		s.fail(w, r, err)
		return q, false
	}
	return q, true
}

func (s *Server) requestAccess(q tenant.Request) (o transfer.Outside, err error) {
	raw, err := s.PortalBox.Open(q.Access, q.AccessContext())
	if err != nil {
		return o, err
	}
	return o, json.Unmarshal([]byte(raw), &o)
}

// closeRequest tells the customer what became of it. The copy itself does
// not depend on it.
func (s *Server) closeRequest(ctx context.Context, q tenant.Request, from, state, by, answer string) bool {
	ts, ok := s.portalStore()
	if !ok {
		return false
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	ok, err := ts.CloseClientRequest(ctx, q.Close(state, by, answer, s.Now()), from)
	if err != nil {
		s.Logf("web: demande %s : %v", q.ID, err)
	}
	return ok
}

// settleRequest closes the request a transfer answers.
func (s *Server) settleRequest(ctx context.Context, t store.Transfer, state string) {
	ts, ok := s.portalStore()
	if !ok || t.Request == "" {
		return
	}
	q, err := ts.ClientRequest(ctx, t.Request)
	if err != nil {
		s.Logf("web: demande %s : %v", t.Request, err)
		return
	}
	s.closeRequest(ctx, q, q.State, state, t.DecidedBy, "")
}

func (s *Server) requestRefuse(w http.ResponseWriter, r *http.Request) {
	q, ok := s.waitingRequest(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	answer, err := tenant.CleanNote(r.PostFormValue("answer"))
	if err != nil || strings.TrimSpace(answer) == "" {
		s.notify(r, &flash{Tone: "error", Title: "Écris une réponse pour le client, 1000 caractères au plus."})
		http.Redirect(w, r, importPath+"?demande="+q.ID, http.StatusSeeOther)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	by := viewerOf(r).Name()
	err = s.audited(ctx, by, "transfer.refuse", q.Customer, "demande "+q.ID, func() error {
		if !s.closeRequest(ctx, q, tenant.RequestWaiting, tenant.RequestRefused, by, answer) {
			return store.ErrConflict
		}
		return nil
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Demande refusée. Le client voit ta réponse dans son espace."})
	http.Redirect(w, r, transfersPath, http.StatusSeeOther)
}
