package portal

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// Changing what a collaborator may open. The rest is in pages.go.

type choice struct {
	Key, Label string
	On         bool
}

type memberData struct {
	ID, Email          string
	Sections, Services []choice
	All, Pages         bool
	Until, Today       string // 2026-12-31
	Error              msg
}

// aMember finds a collaborator of this very customer, still active.
func (s *Server) aMember(r *http.Request, v *visit) (tenant.Access, tenant.Account, error) {
	a, err := s.Store.ClientAccess(r.Context(), r.PathValue("id"))
	if err != nil {
		return a, tenant.Account{}, err
	}
	if v.set.NoMembers || a.Customer != v.access.Customer || a.Owner {
		return a, tenant.Account{}, store.ErrNotFound
	}
	ok, err := tenant.Valid(r.Context(), s.Store, a, s.Now())
	if err == nil && !ok {
		err = store.ErrNotFound
	}
	if err != nil {
		return a, tenant.Account{}, err
	}
	acc, err := s.Store.ClientByID(r.Context(), a.Account)
	return a, acc, err
}

func (s *Server) memberPage(w http.ResponseWriter, r *http.Request, v *visit) {
	a, acc, err := s.aMember(r, v)
	if err != nil {
		s.after(w, r, v, "", msg{}, err)
		return
	}
	s.showMember(w, r, http.StatusOK, v, a, acc, nil)
}

func (s *Server) showMember(w http.ResponseWriter, r *http.Request, code int, v *visit, a tenant.Access, acc tenant.Account, problem error) {
	d := memberData{ID: a.ID, Email: acc.Email, All: a.AllServices, Today: s.Now().In(s.Loc).Format(time.DateOnly)}
	if problem != nil {
		d.Error = m(problem.Error())
	}
	for _, x := range sectionChoices(v.set, v.access.Rights) {
		d.Sections = append(d.Sections, choice{x[0], x[1], slices.Contains(a.Sections, x[0])})
	}
	for _, x := range s.pageChoices(r, v, a.Sections) {
		d.Sections = append(d.Sections, choice{x[0], x[1], slices.Contains(a.Sections, x[0])})
		d.Pages = true
	}
	for _, sv := range v.list() {
		refs, _ := v.view.ServiceRefs([]string{sv.ID})
		d.Services = append(d.Services, choice{sv.ID, sv.Name, slices.Contains(a.Services, refs[0])})
	}
	if a.ExpiresAt != nil {
		d.Until = a.ExpiresAt.In(s.Loc).Format(time.DateOnly)
	}
	s.render(w, r, code, "member", v, page{Title: "Droits d'un collaborateur", Nav: "members", Data: d})
}

func (s *Server) memberSave(w http.ResponseWriter, r *http.Request, v *visit) {
	a, acc, err := s.aMember(r, v)
	if err != nil {
		s.after(w, r, v, "", msg{}, err)
		return
	}
	if v.view == nil {
		s.showMember(w, r, http.StatusConflict, v, a, acc, errors.New("Vos services ne sont pas lisibles en ce moment : réessayez plus tard"))
		return
	}
	rights, err := s.rightsForm(r, v, a.Sections)
	if err == nil {
		err = rights.Check()
	}
	var until *time.Time
	if err == nil {
		until, err = s.lastDay(r.PostFormValue("until"))
	}
	if err != nil {
		a.Rights = rights // what was typed stays on the page
		s.showMember(w, r, http.StatusUnprocessableEntity, v, a, acc, err)
		return
	}
	err = s.audited(r, v.acc.ID, "client.member", v.access.Customer, "accès "+a.ID, func(ctx context.Context) error {
		return s.Store.SetClientAccessRights(ctx, a.ID, rights, until)
	})
	s.did(r, v, err, tenant.EventMember, acc.Name)
	s.after(w, r, v, "/collaborateurs", m("Droits enregistrés, avec effet immédiat."), err)
}

// lastDay is the end of a day typed, nil for none.
func (s *Server) lastDay(text string) (*time.Time, error) {
	if text == "" {
		return nil, nil
	}
	day, err := time.ParseInLocation(time.DateOnly, text, s.Loc)
	end := day.AddDate(0, 0, 1).Add(-time.Second).UTC()
	if now := s.Now(); err != nil || !now.Before(end) || end.After(now.AddDate(10, 0, 0)) {
		return nil, errors.New("Dernier jour : une date à venir, dans les dix ans")
	}
	return &end, nil
}
