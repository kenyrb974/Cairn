package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/store"
)

// PanelGateway is an opt-in backend credential restricted to one panel source
// and one extension. It cannot call the administrative API or choose a source.
type PanelGateway struct {
	Key            string `json:"-"`
	Source         string
	CustomerSource string
	Extension      string
}

func (s *Server) panelGateway(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	g := s.PanelGateway
	if g == nil || len(g.Key) < 32 || g.Source == "" || g.CustomerSource == "" || g.Extension == "" {
		apiFail(w, r, 404, "not_found", "passerelle indisponible")
		return
	}
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(token), []byte(g.Key)) != 1 {
		apiFail(w, r, 401, "unauthorized", "authentification requise")
		return
	}
	if s.Running == nil {
		apiFail(w, r, 503, "unavailable", "extension indisponible")
		return
	}
	if !s.limiter.allow("panel:"+s.clientIP(r), s.Now()) {
		apiFail(w, r, 429, "rate_limited", "trop de demandes")
		return
	}
	var in extension.PanelRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Actor == "" || len(in.Actor) > 100 {
		apiFail(w, r, 422, "bad_request", "identité du panel invalide")
		return
	}
	var audit store.AuditEvent
	if in.Form != "" {
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			apiFail(w, r, 503, "unavailable", "journal indisponible")
			return
		}
		audit = store.AuditEvent{Time: s.Now(), Actor: "panel:" + g.Source + ":" + in.Actor, Action: "extension.panel.form", Target: g.Extension, Step: store.StepIntent, OpID: hex.EncodeToString(nonce[:])}
		if err := s.Store.AppendAudit(r.Context(), audit); err != nil {
			apiFail(w, r, 503, "unavailable", "journal indisponible")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	pages, err := s.Running.Panel(ctx, g.Extension, g.Source, g.CustomerSource, in)
	if audit.OpID != "" {
		audit.Time = s.Now()
		audit.Step = store.StepDone
		if err != nil {
			audit.Step = store.StepUnknown
		}
		if logErr := s.Store.AppendAudit(r.Context(), audit); logErr != nil {
			apiFail(w, r, 503, "unknown", "résultat à vérifier avant de recommencer")
			return
		}
	}
	switch {
	case err == nil:
		writeAPI(w, r, 200, map[string]any{"data": pages})
	case errors.Is(err, extension.ErrPanelDenied):
		apiFail(w, r, 403, "forbidden", "accès incomplet ou inventaire à actualiser")
	case errors.Is(err, extension.ErrPanelChanged):
		apiFail(w, r, 409, "conflict", "la page a changé, rechargez-la")
	default:
		s.Logf("panel gateway: %v", err)
		apiFail(w, r, 503, "unavailable", "Void Connect est momentanément indisponible")
	}
}
