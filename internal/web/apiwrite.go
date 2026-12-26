package web

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/kenyrb974/cairn/internal/action"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

// API writes: POST with a JSON body. The same checks as the console apply
// (confirmation retyped in the body, audit under the token's name), and
// a token needs the ":write" scope of its space.

// actor names a token in the audit log and the ledger.
func (c *apiCall) actor() string { return "api:" + c.token.Name + "/" + c.token.ID }

// decodeJSON reads one JSON object of at most 64 KB. Requiring
// application/json also keeps browsers' cross-site forms out.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		apiFail(w, r, http.StatusUnsupportedMediaType, "unsupported_media_type", "corps attendu en application/json")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		apiFail(w, r, http.StatusBadRequest, "bad_request", "JSON invalide : "+err.Error())
		return false
	}
	if dec.More() {
		apiFail(w, r, http.StatusBadRequest, "bad_request", "un seul objet JSON attendu")
		return false
	}
	return true
}

// actionIn confirms a suspend / unsuspend, like retyping in the CLI.
type actionIn struct {
	Confirm       string `json:"confirm"`                  // identifiant du service (la partie après le dernier « : »)
	ConfirmServer string `json:"confirm_server,omitempty"` // identifiant du serveur : autorise l'action directe sur le panel (droit infra:write)
}

func (s *Server) apiAction(op action.Op) apiHandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, c *apiCall) {
		var in actionIn
		if !decodeJSON(w, r, &in) {
			return
		}
		if in.Confirm == "" {
			apiFail(w, r, http.StatusUnprocessableEntity, "confirmation_required", "confirm doit contenir l'identifiant du service")
			return
		}
		ctx, cancel := s.detached(r)
		defer cancel()
		res := s.runAction(ctx, op, r.PathValue("ref"), c.actor(), in.Confirm, in.ConfirmServer, c.token.Has(store.ScopeInfraWrite))
		res.Output = nonNil(res.Output)
		switch {
		case res.Status == "done" || res.Status == "billing_only":
			writeAPI(w, r, http.StatusOK, res)
		case errors.Is(res.err, action.ErrNoService):
			apiFail(w, r, http.StatusNotFound, "not_found", res.Error)
		case errors.Is(res.err, action.ErrNotRequired):
			apiFail(w, r, http.StatusConflict, "nothing_to_do", res.Error)
		case errors.Is(res.err, errBusy), errors.Is(res.err, action.ErrInUse):
			w.Header().Set("Retry-After", "5")
			apiFail(w, r, http.StatusConflict, "busy", res.Error)
		case errors.Is(res.err, errNoOperator):
			apiFail(w, r, http.StatusServiceUnavailable, "unavailable", res.Error)
		case res.Status == "refused":
			apiFail(w, r, http.StatusUnprocessableEntity, "refused", res.Error)
		default:
			writeAPI(w, r, http.StatusBadGateway, res)
		}
	}
}

func (s *Server) apiEntryAdd(w http.ResponseWriter, r *http.Request, c *apiCall) {
	var in entryInput
	if !decodeJSON(w, r, &in) {
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	e, err := s.appendEntry(ctx, c.actor(), in)
	if err != nil {
		apiFail(w, r, http.StatusUnprocessableEntity, "invalid_entry", err.Error())
		return
	}
	writeAPI(w, r, http.StatusCreated, e)
}

type cancelIn struct {
	Reason  string `json:"reason"`  // motif, écrit dans le livre
	Confirm string `json:"confirm"` // le numéro de l'écriture, retapé
}

func (s *Server) apiEntryCancel(w http.ResponseWriter, r *http.Request, c *apiCall) {
	seq, err := strconv.ParseInt(r.PathValue("seq"), 10, 64)
	if err != nil || seq <= 0 {
		apiFail(w, r, http.StatusBadRequest, "bad_request", "numéro d'écriture invalide")
		return
	}
	var in cancelIn
	if !decodeJSON(w, r, &in) {
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	e, err := s.cancelLedgerEntry(ctx, c.actor(), seq, in.Reason, in.Confirm)
	switch {
	case errors.Is(err, action.ErrAborted):
		apiFail(w, r, http.StatusUnprocessableEntity, "confirmation_mismatch", "confirm doit être le numéro de l'écriture")
	case err != nil:
		apiFail(w, r, http.StatusUnprocessableEntity, "refused", err.Error())
	default:
		writeAPI(w, r, http.StatusCreated, e)
	}
}

type syncResponse struct {
	Data []syncOut `json:"data"`
}

func (s *Server) apiSync(w http.ResponseWriter, r *http.Request, c *apiCall) {
	ctx, cancel := s.detached(r)
	defer cancel()
	res, err := s.importPayments(ctx, c.actor())
	switch {
	case errors.Is(err, errBusy):
		w.Header().Set("Retry-After", "5")
		apiFail(w, r, http.StatusConflict, "busy", err.Error())
	case errors.Is(err, errNoOperator):
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", err.Error())
	case err != nil:
		apiFail(w, r, http.StatusConflict, "refused", err.Error())
	default:
		writeAPI(w, r, http.StatusOK, syncResponse{Data: nonNil(res)})
	}
}

type refreshOut struct {
	CollectedAt time.Time           `json:"collected_at"`
	Services    int                 `json:"services"`
	Servers     int                 `json:"servers"`
	Nodes       int                 `json:"nodes"`
	Errors      []core.CollectError `json:"errors"`
}

func (s *Server) apiRefresh(w http.ResponseWriter, r *http.Request, c *apiCall) {
	ctx, cancel := s.detached(r)
	defer cancel()
	inv, err := s.refreshInventory(ctx, c.actor())
	switch {
	case errors.Is(err, errBusy):
		w.Header().Set("Retry-After", "5")
		apiFail(w, r, http.StatusConflict, "busy", err.Error())
	case errors.Is(err, errNoOperator):
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", err.Error())
	case err != nil:
		s.Logf("api: refresh: %v", err)
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "inventaire non enregistré")
	default:
		writeAPI(w, r, http.StatusOK, refreshOut{CollectedAt: inv.CollectedAt, Services: len(inv.Services), Servers: len(inv.Servers),
			Nodes: len(inv.Nodes), Errors: nonNil(inv.Errors)})
	}
}
