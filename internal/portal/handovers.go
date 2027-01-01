package portal

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// An owner gives a service to another customer: a link, the acceptance of
// the other one, the confirmation of the first, then the staff applies it.
// See tenant.Handover. The one who receives sees the name of the service
// and of who gives it, nothing else before it is theirs.

const handoversKey = "handovers"

var handoverLabels = map[string]string{
	tenant.HandoverOffered:   "Lien envoyé, pas encore accepté",
	tenant.HandoverAccepted:  "Acceptée, à confirmer par la personne qui cède",
	tenant.HandoverConfirmed: "Confirmée, notre équipe s'en occupe",
	tenant.HandoverDone:      "Terminée",
	tenant.HandoverRefused:   "Refusée",
	tenant.HandoverCancelled: "Annulée",
	tenant.HandoverExpired:   "Expirée",
}

var errHandoverGone = errors.New("Cette cession a changé entre-temps : relisez son état")

type handoverRow struct {
	tenant.Handover
	Given   bool // by the customer who looks
	Label   string
	Confirm bool
	Cancel  bool
}

type handoversData struct {
	List     []handoverRow
	Services []tenant.Service
	Refused  []refusedService
	Chosen   string
	Error    msg
}

// refusedService does not meet the conditions of the hoster today.
type refusedService struct{ Name, Why string }

type handoverData struct {
	tenant.Handover
	Secret string
	Spaces []space // where it can be received
	Error  msg
}

func (s *Server) handovers(w http.ResponseWriter, r *http.Request, v *visit) {
	s.showHandovers(w, r, http.StatusOK, v, nil)
}

func (s *Server) showHandovers(w http.ResponseWriter, r *http.Request, code int, v *visit, problem error) {
	if !v.set.Handovers {
		s.after(w, r, v, "", msg{}, store.ErrNotFound)
		return
	}
	list, err := s.Store.HandoversOfCustomer(r.Context(), v.access.Customer)
	if err != nil {
		s.fail(w, r, v.set, err)
		return
	}
	d := handoversData{Chosen: r.FormValue("service")}
	if problem != nil {
		d.Error = m(problem.Error())
	}
	slices.Reverse(list)
	busy := map[string]bool{}
	for _, h := range list {
		st := h.StateAt(s.Now())
		given := h.From == v.access.Customer
		if given && h.Open(s.Now()) {
			busy[tenant.ID(h.Service)] = true
		}
		d.List = append(d.List, handoverRow{h, given, handoverLabels[st], given && st == tenant.HandoverAccepted, h.Open(s.Now())})
	}
	for _, sv := range v.list() {
		if busy[sv.ID] {
			continue
		}
		switch err := v.set.MayGive(sv, s.Now()); {
		case err == nil:
			d.Services = append(d.Services, sv)
		case !errors.Is(err, tenant.ErrNotGivable):
			d.Refused = append(d.Refused, refusedService{sv.Name, err.Error()})
		}
	}
	s.render(w, r, code, "handovers", v, page{Title: "Céder un service", Desc: "Donner un de vos services à un autre client, avec son accord.", Nav: handoversKey, Data: d})
}

func (s *Server) handoverOffer(w http.ResponseWriter, r *http.Request, v *visit) {
	link, err := s.newHandover(r, v)
	switch {
	case err == nil:
		s.redirect(w, r, v, "/cessions", &flash{Tone: "ok", Text: m("Envoyez ce lien à la personne qui reçoit le service. Il ne sera plus affiché."), Secret: v.set.PublicURL + "/cession/" + link})
	case errors.Is(err, store.ErrNotFound) || !known(err):
		s.after(w, r, v, "", msg{}, err)
	default:
		s.showHandovers(w, r, http.StatusUnprocessableEntity, v, err)
	}
}

func (s *Server) newHandover(r *http.Request, v *visit) (link string, err error) {
	if !v.set.Handovers {
		return "", store.ErrNotFound
	}
	var sv tenant.Service
	if v.view != nil {
		sv, _ = v.view.Service(r.PostFormValue("service"))
	}
	if err := v.set.MayGive(sv, s.Now()); err != nil {
		return "", err
	}
	if r.PostFormValue("agree") == "" {
		return "", errors.New("Cochez la case pour donner votre accord")
	}
	refs, _ := v.view.ServiceRefs([]string{sv.ID})
	h := tenant.Handover{Service: refs[0], Name: sv.Name, From: v.access.Customer, Access: v.access.ID, FromBy: v.acc.ID, FromName: v.acc.Name}
	err = s.audited(r, v.acc.ID, "client.handover.offer", v.access.Customer, "cession de "+h.Service, func(ctx context.Context) (err error) {
		link, err = tenant.Offer(ctx, s.Store, h, s.Now())
		return err
	})
	s.did(r, v, err, tenant.EventHandover, h.Name)
	return link, err
}

// offered finds the handover of a link that still waits for someone, and
// checks that who gives it still can.
func (s *Server) offered(r *http.Request, v *visit) (h tenant.Handover, err error) {
	if !v.set.Handovers {
		return h, store.ErrNotFound
	}
	if h, err = s.Store.HandoverByHash(r.Context(), tenant.Hash(r.PathValue("secret"))); err != nil {
		return h, err
	}
	if h.StateAt(s.Now()) != tenant.HandoverOffered {
		return h, store.ErrNotFound
	}
	a, err := s.Store.ClientAccess(r.Context(), h.Access)
	if err != nil {
		return h, err
	}
	ok, err := tenant.Valid(r.Context(), s.Store, a, s.Now())
	if err != nil {
		return h, err
	}
	if !ok || !a.Owner || a.Customer != h.From {
		return h, store.ErrNotFound
	}
	ix, err := s.index(r.Context(), a.Customer)
	if err != nil {
		return h, err
	}
	view, err := ix.View(a, s.Now())
	if errors.Is(err, tenant.ErrNoCustomer) {
		return h, store.ErrNotFound
	}
	if err != nil {
		return h, err
	}
	if sv, _ := view.Service(tenant.ID(h.Service)); v.set.MayGive(sv, s.Now()) != nil {
		return h, store.ErrNotFound
	}
	return h, nil
}

// receivers are the spaces of the visitor that may receive it: their own
// ones, but not the one that gives.
func (v *visit) receivers(h tenant.Handover) []space {
	var out []space
	for i, a := range v.accesses {
		if a.Owner && a.Customer != h.From {
			out = append(out, v.spaces[i])
		}
	}
	return out
}

func (s *Server) handoverPage(w http.ResponseWriter, r *http.Request, v *visit) {
	h, err := s.offered(r, v)
	s.showHandover(w, r, http.StatusOK, v, h, err, msg{})
}

func (s *Server) showHandover(w http.ResponseWriter, r *http.Request, code int, v *visit, h tenant.Handover, err error, problem msg) {
	if errors.Is(err, store.ErrNotFound) {
		s.render(w, r, http.StatusNotFound, "error", v, page{Title: "Lien inutilisable", Data: "Ce lien a déjà servi, a expiré ou a été annulé. Demandez-en un autre à la personne qui vous l'a envoyé."})
		return
	}
	if err != nil {
		s.fail(w, r, v.set, err)
		return
	}
	s.render(w, r, code, "handover", v, page{Title: "Recevoir un service", Nav: handoversKey, Data: handoverData{h, r.PathValue("secret"), v.receivers(h), problem}})
}

func (s *Server) handoverAccept(w http.ResponseWriter, r *http.Request, v *visit) {
	h, err := s.offered(r, v)
	if err != nil {
		s.showHandover(w, r, 0, v, h, err, msg{})
		return
	}
	id := r.PostFormValue("access")
	i := slices.IndexFunc(v.accesses, func(a tenant.Access) bool { return a.ID == id })
	if i < 0 || !v.accesses[i].Owner || v.accesses[i].Customer == h.From {
		s.showHandover(w, r, http.StatusUnprocessableEntity, v, h, nil, m("Choisissez le compte client qui reçoit le service"))
		return
	}
	if r.PostFormValue("agree") == "" {
		s.showHandover(w, r, http.StatusUnprocessableEntity, v, h, nil, m("Cochez la case pour donner votre accord"))
		return
	}
	to := v.accesses[i]
	err = s.moveHandover(r, v, h.Accept(to, v.acc, s.Now()), "client.handover.accept", to.Customer, tenant.HandoverOffered)
	if errors.Is(err, errHandoverGone) {
		s.showHandover(w, r, 0, v, h, store.ErrNotFound, msg{})
		return
	}
	if err == nil {
		s.keep(r, v.sess.id, func(x *session) { x.access = to.ID }) // where they can follow it
	}
	s.after(w, r, v, "/cessions", m("C'est accepté. Prévenez la personne qui vous cède le service : elle doit maintenant confirmer."), err)
}

func (s *Server) moveHandover(r *http.Request, v *visit, h tenant.Handover, action, customer, from string) error {
	err := s.audited(r, v.acc.ID, action, customer, "cession "+h.ID+" de "+h.Service, func(ctx context.Context) error {
		ok, err := s.Store.MoveHandover(ctx, h, from)
		if err == nil && !ok {
			err = errHandoverGone
		}
		return err
	})
	if err == nil {
		s.record(r, v.set, tenant.Event{Customer: customer, Account: v.acc.ID, Kind: strings.TrimPrefix(action, "client."), About: h.Name})
	}
	return err
}

// settled answers a form of the list.
func (s *Server) settled(w http.ResponseWriter, r *http.Request, v *visit, done msg, err error) {
	if err != nil && known(err) {
		s.showHandovers(w, r, http.StatusConflict, v, err)
		return
	}
	s.after(w, r, v, "/cessions", done, err)
}

func (s *Server) handoverConfirm(w http.ResponseWriter, r *http.Request, v *visit) {
	h, err := s.Store.Handover(r.Context(), r.PathValue("id"))
	if err == nil && (!v.set.Handovers || h.From != v.access.Customer) {
		err = store.ErrNotFound
	}
	if err == nil {
		var sv tenant.Service
		if v.view != nil {
			sv, _ = v.view.Service(tenant.ID(h.Service))
		}
		// The person they saw, and not another who came in since.
		if h.StateAt(s.Now()) != tenant.HandoverAccepted || h.ToBy != r.PostFormValue("to") {
			err = errHandoverGone
		} else if err = v.set.MayGive(sv, s.Now()); errors.Is(err, tenant.ErrNotGivable) {
			err = errHandoverGone
		} else if err == nil {
			err = s.moveHandover(r, v, h.Confirm(s.Now()), "client.handover.confirm", h.From, tenant.HandoverAccepted)
		}
	}
	s.settled(w, r, v, m("Cession confirmée. Notre équipe s'en occupe, et le service reste à vous jusque-là."), err)
}

func (s *Server) handoverCancel(w http.ResponseWriter, r *http.Request, v *visit) {
	h, err := s.Store.Handover(r.Context(), r.PathValue("id"))
	if err == nil && (!v.set.Handovers || h.From != v.access.Customer && h.To != v.access.Customer) {
		err = store.ErrNotFound
	}
	if err == nil {
		if h.Open(s.Now()) {
			err = s.moveHandover(r, v, h.Close(tenant.HandoverCancelled, "client:"+v.acc.ID, "", s.Now()), "client.handover.cancel", v.access.Customer, h.State)
		} else {
			err = errHandoverGone
		}
	}
	s.settled(w, r, v, m("Cession annulée."), err)
}

// handoverNotices reminds the giver that someone waits for them, and tells
// both what the team did.
func (s *Server) handoverNotices(ctx context.Context, v *visit) ([]notice, error) {
	if !v.set.Handovers || !v.access.Owner {
		return nil, nil
	}
	list, err := s.Store.HandoversOfCustomer(ctx, v.access.Customer)
	if err != nil {
		return nil, err
	}
	var out []notice
	for _, h := range list {
		add := func(tone string, text msg) {
			if h.ClosedAt != nil && s.Now().Sub(*h.ClosedAt) < noticeKeep {
				out = append(out, notice{Key: handoverNotice + ":" + h.ID + ":" + h.State, Kind: handoverNotice, Tone: tone, At: *h.ClosedAt, URL: "/cessions", Text: text})
			}
		}
		switch gives := h.From == v.access.Customer; {
		case h.State == tenant.HandoverDone && gives:
			add("ok", m("%s est maintenant à %s.", h.Name, h.ToName))
		case h.State == tenant.HandoverDone:
			add("ok", m("%s est maintenant à vous.", h.Name))
		case h.State == tenant.HandoverRefused:
			add("warn", m("%s : notre équipe refuse la cession. Lisez sa réponse.", h.Name))
		case gives && h.StateAt(s.Now()) == tenant.HandoverAccepted:
			out = append(out, notice{Key: "handover:" + h.ID, Kind: handoverNotice, Tone: "warn", At: *h.AcceptedAt, URL: "/cessions",
				Text: m("%s accepte de recevoir %s : à vous de confirmer.", h.ToName, h.Name)})
		}
	}
	return out, nil
}
