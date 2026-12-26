package web

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// Services that two customers agreed to pass from one to the other in the
// portal. The staff changes the holder in the billing system and the panel,
// then says so here: Cairn writes to neither.

const handoversPath = "/facturation/cessions"

var handoverLabels = map[string]string{
	tenant.HandoverOffered:   "Attend le client qui reçoit",
	tenant.HandoverAccepted:  "Attend le client qui cède",
	tenant.HandoverConfirmed: "À faire",
	tenant.HandoverDone:      "Faite",
	tenant.HandoverRefused:   "Refusée",
	tenant.HandoverCancelled: "Annulée par un client",
	tenant.HandoverExpired:   "Expirée",
}

type handoverRow struct {
	tenant.Handover
	Label          string
	FromURL, ToURL string
	FromFile       string // names of the customers in the billing system
	ToFile         string
	Service        *serviceRow // nil: no longer in the inventory
	ServiceURL     string
	Applied        bool // the last inventory gives it to the new customer
}

type handoversData struct {
	Waiting []handoverRow // for the staff, the oldest first
	Others  []handoverRow // newest first
	On      bool
}

func (s *Server) handoverRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+handoversPath, s.space(store.PermCustomers, s.handoversPage))
	mux.HandleFunc("POST "+handoversPath+"/{id}/faite", s.writer(store.PermCustomers, s.handoverDone))
	mux.HandleFunc("POST "+handoversPath+"/{id}/refuser", s.writer(store.PermCustomers, s.handoverRefuse))
}

// holder is the reference of the customer who has a service, "" when
// unknown.
func (ix *index) holder(sv core.Service) string {
	if sv.CustomerRef == "" && sv.CustomerID != "" {
		return core.SourceRef{System: sv.Ref.System, Instance: sv.Ref.Instance, ID: sv.CustomerID}.String()
	}
	if c := ix.customerOf(sv); c != nil {
		return c.Ref.String()
	}
	return ""
}

func (ix *index) handoverRow(s *Server, h tenant.Handover) handoverRow {
	row := handoverRow{Handover: h, Label: handoverLabels[h.StateAt(s.Now())]}
	file := func(ref string) (name, url string) {
		if c := ix.customerByRef(ref); c != nil {
			return firstNonEmpty(c.Name, c.Email, ref), "/facturation/clients/" + refURL(c.Ref)
		}
		return ref, ""
	}
	row.FromFile, row.FromURL = file(h.From)
	if h.To != "" {
		row.ToFile, row.ToURL = file(h.To)
	}
	if sv, ok := ix.services[h.Service]; ok {
		r := ix.serviceRow(sv)
		row.Service, row.ServiceURL, row.Applied = &r, "/facturation/services/"+refURL(sv.Ref), h.To != "" && ix.holder(sv) == h.To
	}
	return row
}

// waitingHandovers counts those the customers have both agreed to.
func (s *Server) waitingHandovers(ctx context.Context) (int, error) {
	ts, ok := s.portalStore()
	if !ok {
		return 0, nil
	}
	list, err := ts.Handovers(ctx, 500)
	n := 0
	for _, h := range list {
		if h.State == tenant.HandoverConfirmed {
			n++
		}
	}
	return n, err
}

func (s *Server) handoversPage(w http.ResponseWriter, r *http.Request) {
	ts, ok := s.portalStore()
	if !ok {
		s.notFound(w, r)
		return
	}
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	set, err := ts.PortalSettings(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	list, err := ts.Handovers(r.Context(), 500)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := handoversData{On: set.Handovers}
	for _, h := range list {
		row := ix.handoverRow(s, h)
		if h.State == tenant.HandoverConfirmed {
			d.Waiting = append([]handoverRow{row}, d.Waiting...)
		} else if len(d.Others) < pageSize {
			d.Others = append(d.Others, row)
		}
	}
	s.render(w, r, http.StatusOK, "handovers", view{Title: "Cessions de services", Nav: "customers", Snapshot: snap,
		Desc: "Les services qu'un client donne à un autre, une fois que les deux sont d'accord.", Crumbs: []crumb{{"Clients", customersPath}}, Data: d})
}

func (s *Server) handoverDone(w http.ResponseWriter, r *http.Request) {
	ix, _ := s.load(w, r)
	if ix == nil {
		return
	}
	s.closeHandover(w, r, tenant.HandoverDone, "handover.done", "Cession terminée. Les deux clients le voient dans leur espace.", func(h tenant.Handover) error {
		if !ix.handoverRow(s, h).Applied && r.PostFormValue("sure") == "" {
			return errors.New("La dernière lecture ne donne pas ce service au nouveau client : rafraîchis les données, ou coche la case")
		}
		return nil
	})
}

func (s *Server) handoverRefuse(w http.ResponseWriter, r *http.Request) {
	s.closeHandover(w, r, tenant.HandoverRefused, "handover.refuse", "Cession refusée. Les deux clients voient ta réponse dans leur espace.", func(tenant.Handover) error {
		if strings.TrimSpace(r.PostFormValue("answer")) == "" {
			return errors.New("Écris une réponse pour les deux clients, 1000 caractères au plus.")
		}
		return nil
	})
}

func (s *Server) closeHandover(w http.ResponseWriter, r *http.Request, state, action, done string, check func(tenant.Handover) error) {
	ts, ok := s.portalStore()
	if !ok {
		s.notFound(w, r)
		return
	}
	h, err := ts.Handover(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) || err == nil && h.State != tenant.HandoverConfirmed {
		s.notFound(w, r) // cancelled, or answered by someone else
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	answer, err := tenant.CleanNote(r.PostFormValue("answer"))
	if err != nil {
		err = errors.New("Écris une réponse pour les deux clients, 1000 caractères au plus.")
	} else {
		err = check(h)
	}
	if err != nil {
		s.notify(r, &flash{Tone: "error", Title: err.Error()})
		http.Redirect(w, r, handoversPath, http.StatusSeeOther)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	by := viewerOf(r).Name()
	err = s.audited(ctx, by, action, h.Service, "cession "+h.ID+" de "+h.From+" à "+h.To, func() error {
		ok, err := ts.MoveHandover(ctx, h.Close(state, by, answer, s.Now()), tenant.HandoverConfirmed)
		if err == nil && !ok {
			err = store.ErrConflict
		}
		return err
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: done})
	http.Redirect(w, r, handoversPath, http.StatusSeeOther)
}
