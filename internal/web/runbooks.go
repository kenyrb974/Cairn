package web

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/automate"
	"github.com/kenyrb974/cairn/internal/drift"
	"github.com/kenyrb974/cairn/internal/store"
)

// Runbooks: what the team does when something happens, and the trace of each
// time it was done. Cairn runs no step: a link leads to the page where a
// person acts, with its usual confirmation.

const (
	runbooksPath    = "/procedures"
	runbookUsesPath = "/suivis"
	runbookUsesMax  = 50 // shown
)

func runbookURL(id string) string    { return runbooksPath + "/" + url.PathEscape(id) }
func runbookUseURL(id string) string { return runbookUsesPath + "/" + url.PathEscape(id) }

func (s *Server) runbookRoutes(mux *http.ServeMux) {
	if s.runbookStore() == nil {
		return
	}
	const p = store.PermRunbooks
	mux.HandleFunc("GET "+runbooksPath, s.space(p, s.runbooksPage))
	mux.HandleFunc("GET "+runbooksPath+"/nouvelle", s.writer(p, s.runbookForm))
	mux.HandleFunc("POST "+runbooksPath+"/nouvelle", s.writer(p, s.runbookSave))
	mux.HandleFunc("GET "+runbooksPath+"/{id}", s.space(p, s.runbookPage))
	mux.HandleFunc("GET "+runbooksPath+"/{id}/modifier", s.writer(p, s.runbookForm))
	mux.HandleFunc("POST "+runbooksPath+"/{id}/modifier", s.writer(p, s.runbookSave))
	mux.HandleFunc("POST "+runbooksPath+"/{id}/supprimer", s.writer(p, s.runbookDelete))
	mux.HandleFunc("POST "+runbooksPath+"/{id}/suivre", s.writer(p, s.runbookStart))
	mux.HandleFunc("GET "+runbookUsesPath+"/{id}", s.space(p, s.runbookUsePage))
	mux.HandleFunc("POST "+runbookUsesPath+"/{id}/etape", s.writer(p, s.runbookStep))
	mux.HandleFunc("POST "+runbookUsesPath+"/{id}/finir", s.writer(p, s.runbookEnd))
}

func (s *Server) runbookStore() store.RunbookStore {
	rs, _ := s.Store.(store.RunbookStore)
	return rs
}

// runbooksByRule groups what the viewer may read by the anomaly it answers.
func (s *Server) runbooksByRule(r *http.Request) (map[string][]store.Runbook, error) {
	rs := s.runbookStore()
	if rs == nil || !viewerOf(r).CanRead(store.PermRunbooks) {
		return nil, nil
	}
	list, err := rs.Runbooks(r.Context())
	if err != nil {
		return nil, err
	}
	out := map[string][]store.Runbook{}
	for _, x := range list {
		for _, c := range x.Codes {
			out[c] = append(out[c], x)
		}
	}
	return out, nil
}

// renderRunbook shows a page of this area. Only the date of the inventory
// needs one: a runbook also serves when Cairn reads nothing.
func (s *Server) renderRunbook(w http.ResponseWriter, r *http.Request, status int, page, title string, data any) {
	_, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.Logf("web: %v", err)
	}
	s.render(w, r, status, page, view{Title: title, Nav: "runbooks", Snapshot: snap, Data: data})
}

func (s *Server) runbookFailed(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	s.fail(w, r, err)
}

type runbooksData struct {
	List []store.Runbook
	Open []store.RunbookUse
	Done []store.RunbookUse
}

func (s *Server) runbooksPage(w http.ResponseWriter, r *http.Request) {
	list, err := s.runbookStore().Runbooks(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	uses, err := s.runbookStore().RunbookUses(r.Context(), runbookUsesMax)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := runbooksData{List: list}
	for _, u := range uses {
		if !mayFollow(r, u) {
			continue
		}
		if u.EndedAt == nil {
			d.Open = append(d.Open, u)
		} else {
			d.Done = append(d.Done, u)
		}
	}
	s.renderRunbook(w, r, http.StatusOK, "runbooks", "Procédures", d)
}

func (s *Server) runbookPage(w http.ResponseWriter, r *http.Request) {
	x, err := s.runbookStore().RunbookByID(r.Context(), r.PathValue("id"))
	if err != nil {
		s.runbookFailed(w, r, err)
		return
	}
	s.renderRunbook(w, r, http.StatusOK, "runbook", "Procédure", x)
}

// --- writing one --------------------------------------------------------------------------

type runbookFormData struct {
	Runbook store.Runbook
	Steps   string // as typed
	Rules   []option
	Action  string
	Error   string
}

func (s *Server) runbookForm(w http.ResponseWriter, r *http.Request) {
	var x store.Runbook
	if id := r.PathValue("id"); id != "" {
		var err error
		if x, err = s.runbookStore().RunbookByID(r.Context(), id); err != nil {
			s.runbookFailed(w, r, err)
			return
		}
	} else if c := r.URL.Query().Get("code"); ruleTextFR[c] != "" {
		x.Codes = []string{c}
	}
	s.renderRunbookForm(w, r, http.StatusOK, runbookFormData{Runbook: x, Steps: x.Text()})
}

func (s *Server) renderRunbookForm(w http.ResponseWriter, r *http.Request, status int, d runbookFormData) {
	d.Action = r.URL.Path
	for _, rule := range drift.Rules {
		d.Rules = append(d.Rules, option{Value: rule.Code, Label: ruleTextFR[rule.Code], Selected: d.Runbook.Answers(rule.Code)})
	}
	title := "Nouvelle procédure"
	if r.PathValue("id") != "" {
		title = "Modifier la procédure"
	}
	s.renderRunbook(w, r, status, "runbook_form", title, d)
}

func (s *Server) runbookSave(w http.ResponseWriter, r *http.Request) {
	x := store.Runbook{ID: r.PathValue("id"), Title: strings.TrimSpace(r.PostFormValue("title")), When: strings.TrimSpace(r.PostFormValue("when")),
		By: viewerOf(r).Name(), UpdatedAt: s.Now().UTC()}
	for _, rule := range drift.Rules { // known codes only, in order
		for _, c := range r.PostForm["code"] {
			if c == rule.Code && !x.Answers(c) {
				x.Codes = append(x.Codes, c)
			}
		}
	}
	act := "runbook.create"
	if x.ID == "" {
		x.ID = rand.Text()[:20]
	} else {
		act = "runbook.change"
		x.Rev, _ = strconv.Atoi(r.PostFormValue("rev"))
		if x.Rev < 1 { // 0 would create it again
			s.notFound(w, r)
			return
		}
	}
	d := runbookFormData{Runbook: x, Steps: r.PostFormValue("steps")}
	steps, err := store.ParseSteps(d.Steps)
	switch {
	case x.Title == "" || utf8.RuneCountInString(x.Title) > 120:
		d.Error = "Titre : de 1 à 120 caractères."
	case utf8.RuneCountInString(x.When) > 1000:
		d.Error = "Quand s'en servir : 1000 caractères au plus."
	case err != nil:
		d.Error = err.Error() + "."
	}
	if d.Error != "" {
		s.renderRunbookForm(w, r, http.StatusUnprocessableEntity, d)
		return
	}
	x.Steps = steps
	ctx, cancel := s.detached(r)
	defer cancel()
	err = s.audited(ctx, x.By, act, "runbook:"+x.ID, x.Title, func() error { return s.runbookStore().SaveRunbook(ctx, x) })
	if errors.Is(err, store.ErrConflict) {
		d.Error = "Quelqu'un a modifié ou supprimé cette procédure entre-temps. Rien n'a été enregistré : copie ton texte, puis rouvre-la."
		s.renderRunbookForm(w, r, http.StatusConflict, d)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Procédure enregistrée."})
	http.Redirect(w, r, runbookURL(x.ID), http.StatusSeeOther)
}

func (s *Server) runbookDelete(w http.ResponseWriter, r *http.Request) {
	x, err := s.runbookStore().RunbookByID(r.Context(), r.PathValue("id"))
	if err != nil {
		s.runbookFailed(w, r, err)
		return
	}
	if r.PostFormValue("sure") != "yes" {
		s.notify(r, &flash{Tone: "error", Title: "Coche la case pour confirmer. Rien n'a été supprimé."})
		http.Redirect(w, r, runbookURL(x.ID), http.StatusSeeOther)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	err = s.audited(ctx, viewerOf(r).Name(), "runbook.delete", "runbook:"+x.ID, x.Title, func() error { return s.runbookStore().DeleteRunbook(ctx, x.ID) })
	if err != nil {
		s.runbookFailed(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Procédure supprimée. Ses suivis restent."})
	http.Redirect(w, r, runbooksPath, http.StatusSeeOther)
}

// --- following one ------------------------------------------------------------------------

func (s *Server) runbookStart(w http.ResponseWriter, r *http.Request) {
	x, err := s.runbookStore().RunbookByID(r.Context(), r.PathValue("id"))
	if err != nil {
		s.runbookFailed(w, r, err)
		return
	}
	u := store.UseOf(x)
	u.ID, u.About, u.By, u.StartedAt = rand.Text()[:20], truncate(strings.TrimSpace(r.PostFormValue("about")), 200), viewerOf(r).Name(), s.Now().UTC()
	ctx, cancel := s.detached(r)
	defer cancel()
	err = s.audited(ctx, u.By, "runbook.start", "runbook:"+x.ID, strings.TrimSpace(x.Title+" "+u.About), func() error { return s.runbookStore().SaveRunbookUse(ctx, u) })
	if err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, runbookUseURL(u.ID), http.StatusSeeOther)
}

// OpenRunbook opens the runbook of an automation, for a person to follow.
// One at a time by rule: a problem that comes and goes opens it once.
func (s *Server) OpenRunbook(ctx context.Context, rule automate.Rule, lines []string) (use, title string, err error) {
	rs := s.runbookStore()
	if rs == nil {
		return "", "", store.ErrNotFound
	}
	if u, err := rs.OpenRunbookUse(ctx, rule.ID, rule.Runbook); err == nil {
		return u.ID, u.Title, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return "", "", err
	}
	x, err := rs.RunbookByID(ctx, rule.Runbook)
	if err != nil {
		return "", "", err
	}
	t, _ := automate.TriggerByID(rule.Trigger)
	u := store.UseOf(x)
	u.ID, u.Rule, u.Perm, u.By, u.StartedAt = rand.Text()[:20], rule.ID, t.Perm, "Cairn", s.Now().UTC()
	u.About = truncate(rule.Name+" : "+strings.Join(lines, " ; "), 200)
	return u.ID, u.Title, rs.SaveRunbookUse(ctx, u)
}

// useOf reads the use of the address. One opened by an automation names
// what its rule watches: it asks for that area too.
func (s *Server) useOf(r *http.Request) (store.RunbookUse, error) {
	u, err := s.runbookStore().RunbookUse(r.Context(), r.PathValue("id"))
	if err == nil && !mayFollow(r, u) {
		err = store.ErrNotFound
	}
	return u, err
}

func mayFollow(r *http.Request, u store.RunbookUse) bool {
	return u.Perm == "" || viewerOf(r).CanRead(u.Perm)
}

type runbookUseData struct {
	store.RunbookUse
	Next int // first step nobody answered, -1 when none
}

func (s *Server) runbookUsePage(w http.ResponseWriter, r *http.Request) {
	u, err := s.useOf(r)
	if err != nil {
		s.runbookFailed(w, r, err)
		return
	}
	d := runbookUseData{RunbookUse: u, Next: -1}
	for i, st := range u.Steps {
		if st.State == "" {
			d.Next = i
			break
		}
	}
	s.renderRunbook(w, r, http.StatusOK, "runbook_use", "Suivi d'une procédure", d)
}

// errTooLate: someone else already answered this step, or ended it.
var errTooLate = errors.New("already answered")

// changeUse saves a change of one use, again when another person saved
// another step at the same time.
func (s *Server) changeUse(ctx context.Context, id string, change func(*store.RunbookUse) error) error {
	for try := 0; ; try++ {
		u, err := s.runbookStore().RunbookUse(ctx, id)
		if err != nil {
			return err
		}
		if u.EndedAt != nil {
			return errTooLate
		}
		if err = change(&u); err != nil {
			return err
		}
		if err = s.runbookStore().SaveRunbookUse(ctx, u); !errors.Is(err, store.ErrConflict) || try == 5 {
			return err
		}
	}
}

func (s *Server) useChanged(w http.ResponseWriter, r *http.Request, id, anchor string, err error) {
	switch {
	case errors.Is(err, errTooLate), errors.Is(err, store.ErrConflict):
		s.notify(r, &flash{Tone: "warn", Title: "Quelqu'un d'autre vient de répondre : voici où en est la procédure."})
	case err != nil:
		s.runbookFailed(w, r, err)
		return
	}
	http.Redirect(w, r, runbookUseURL(id)+anchor, http.StatusSeeOther)
}

func (s *Server) runbookStep(w http.ResponseWriter, r *http.Request) {
	id, state := r.PathValue("id"), r.PostFormValue("state")
	n, err := strconv.Atoi(r.PostFormValue("step"))
	if err != nil || state != "" && state != store.UseDone && state != store.UseSkipped {
		s.notFound(w, r)
		return
	}
	if _, err := s.useOf(r); err != nil {
		s.runbookFailed(w, r, err)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	now := s.Now().UTC()
	err = s.changeUse(ctx, id, func(u *store.RunbookUse) error {
		if n < 0 || n >= len(u.Steps) {
			return store.ErrNotFound
		}
		st := &u.Steps[n]
		if (st.State == "") == (state == "") {
			return errTooLate
		}
		*st = store.UseStep{RunbookStep: st.RunbookStep, State: state}
		if state != "" {
			st.By, st.At, st.Note = viewerOf(r).Name(), &now, truncate(strings.TrimSpace(r.PostFormValue("note")), 500)
		}
		return nil
	})
	s.useChanged(w, r, id, "#etape-"+strconv.Itoa(n), err)
}

func (s *Server) runbookEnd(w http.ResponseWriter, r *http.Request) {
	id, by, now := r.PathValue("id"), viewerOf(r).Name(), s.Now().UTC()
	solved := r.PostFormValue("solved") == "yes"
	ctx, cancel := s.detached(r)
	defer cancel()
	u, err := s.useOf(r)
	if err == nil {
		err = s.audited(ctx, by, "runbook.end", "runbook:"+u.Runbook, cmp.Or(u.About, u.Title), func() error {
			return s.changeUse(ctx, id, func(u *store.RunbookUse) error {
				u.EndedAt, u.EndedBy, u.Solved, u.Note = &now, by, solved, truncate(strings.TrimSpace(r.PostFormValue("note")), 1000)
				return nil
			})
		})
	}
	s.useChanged(w, r, id, "", err)
}
