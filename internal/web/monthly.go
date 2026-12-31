package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/monthly"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
)

// The file of a month: a report and the registers, to keep or to send to an
// accountant. See internal/monthly.

const monthlyPath = "/facturation/dossier"

func (s *Server) monthlyRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+monthlyPath, s.space(store.PermFinance, s.monthlyPage))
	mux.HandleFunc("GET "+monthlyPath+".zip", s.space(store.PermFinance, s.monthlyZip))
	mux.HandleFunc("POST "+monthlyPath, s.writer(store.PermFinance, s.monthlySave))
}

type monthlyPart struct {
	monthly.Part
	On bool
}

type monthlyData struct {
	Problem, Hint string
	Setup         bool
	Month, Label  string
	Months        []option
	Running       bool
	Sections      []monthly.Section
	Hidden        bool // the role does not show everything
	Parts, Files  []monthlyPart
	Settable      bool
	Version       int
	Scheduled     bool
}

// monthlyChoice is what the file holds, as set by the team.
func (s *Server) monthlyChoice() (monthly.Choice, int) {
	if s.Settings == nil {
		return monthly.Everything(), 0
	}
	st := s.Settings.State()
	return st.Monthly, st.MonthlyMeta.Version
}

// monthlyPerms: the file never says more than the pages of the account or
// token that asks for it.
var monthlyPerms = map[string]string{"customers": store.PermCustomers, "sla": store.PermSLA, "incidents": store.PermStatus}

func monthlyFor(c monthly.Choice, can func(string) bool) (monthly.Choice, bool) {
	all := len(c.Sections)
	c.Sections = slices.DeleteFunc(slices.Clone(c.Sections), func(k string) bool { return monthlyPerms[k] != "" && !can(monthlyPerms[k]) })
	return c, len(c.Sections) < all
}

func (s *Server) loadMonth(r *http.Request, inv *core.Inventory) (*monthly.Month, string, string, error) {
	fin, _, problem, hint := s.financeInputs(r)
	if problem != "" {
		return nil, problem, hint, nil
	}
	first, err := monthly.Parse(r.URL.Query().Get("month"), s.Now(), s.Loc)
	if err != nil {
		return nil, "", "", err
	}
	m, err := monthly.Load(r.Context(), monthly.Source{Store: s.Store, Settings: fin, Inv: inv, Loc: s.Loc, Now: s.Now()}, first)
	return m, "", "", err
}

func (s *Server) monthlyPage(w http.ResponseWriter, r *http.Request) {
	inv, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	m, problem, hint, err := s.loadMonth(r, inv)
	if errors.Is(err, monthly.ErrMonth) {
		http.Redirect(w, r, monthlyPath, http.StatusSeeOther)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := monthlyData{Problem: problem, Hint: hint, Settable: s.Settings != nil}
	if m == nil {
		fin, err := s.settings()
		d.Setup = err == nil && fin == nil && s.Settings != nil
		s.render(w, r, http.StatusOK, "monthly", view{Title: "Dossier du mois", Nav: "monthly", Snapshot: snap, Data: d})
		return
	}
	choice, version := s.monthlyChoice()
	d.Version = version
	for _, p := range monthly.Sections {
		d.Parts = append(d.Parts, monthlyPart{p, slices.Contains(choice.Sections, p.Key)})
	}
	for _, p := range monthly.Files {
		d.Files = append(d.Files, monthlyPart{p, slices.Contains(choice.Files, p.Key)})
	}
	if s.Settings != nil {
		sp := s.Settings.State().Tasks.MonthlyFile
		d.Scheduled = sp != nil && !sp.Disabled
	}
	shown, hidden := monthlyFor(choice, viewerOf(r).CanRead)
	d.Hidden, d.Sections = hidden, m.Sections(shown.Sections)
	d.Month, d.Label, d.Running = m.First.Format("2006-01"), monthly.Label(m.First), m.Running
	current, _ := monthly.Parse(s.Now().In(s.Loc).Format("2006-01"), s.Now(), s.Loc)
	for at := current; !at.Before(current.AddDate(0, -23, 0)) || at.Equal(m.First); at = at.AddDate(0, -1, 0) {
		d.Months = append(d.Months, option{Value: at.Format("2006-01"), Label: monthly.Label(at), Selected: at.Equal(m.First)})
	}
	if m.First.Before(current.AddDate(0, -23, 0)) {
		d.Months = append(d.Months, option{Value: d.Month, Label: d.Label, Selected: true})
	}
	s.render(w, r, http.StatusOK, "monthly", view{Title: "Dossier du mois", Nav: "monthly", Snapshot: snap, Data: d})
}

func (s *Server) sendMonth(w http.ResponseWriter, r *http.Request, m *monthly.Month, c monthly.Choice) error {
	raw, err := m.Bytes(c)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+m.Name()+`"`)
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, "", time.Time{}, strings.NewReader(string(raw)))
	return nil
}

func (s *Server) monthlyZip(w http.ResponseWriter, r *http.Request) {
	inv, _, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	m, problem, _, err := s.loadMonth(r, inv)
	switch {
	case problem != "":
		http.Error(w, problem, http.StatusConflict)
		return
	case errors.Is(err, monthly.ErrMonth):
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case err == nil:
		choice, _ := s.monthlyChoice()
		choice, _ = monthlyFor(choice, viewerOf(r).CanRead)
		err = s.sendMonth(w, r, m, choice)
	}
	if err != nil {
		s.fail(w, r, err)
	}
}

func (s *Server) monthlySave(w http.ResponseWriter, r *http.Request) {
	if s.Settings == nil {
		s.notFound(w, r)
		return
	}
	version := formVersion(r)
	c := monthly.Choice{Sections: r.PostForm["section"], Files: r.PostForm["file"]}
	s.changeSetting(w, r, "settings.monthly", "setting:"+settings.KeyMonthly, strings.Join(append(slices.Clone(c.Sections), c.Files...), " "),
		"Contenu du dossier enregistré.", monthlyPath, false, func(ctx context.Context, actor string) error {
			return s.Settings.SaveMonthly(ctx, c, version, actor)
		})
}

func (s *Server) apiMonthly(w http.ResponseWriter, r *http.Request, c *apiCall) {
	inv, _, err := s.loadInventory(r.Context())
	if err != nil {
		s.Logf("api: inventory: %v", err)
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "inventaire indisponible")
		return
	}
	m, problem, _, err := s.loadMonth(r, inv)
	switch {
	case problem != "":
		apiFail(w, r, http.StatusConflict, "not_configured", problem)
		return
	case errors.Is(err, monthly.ErrMonth):
		apiFail(w, r, http.StatusBadRequest, "bad_request", err.Error())
		return
	case err == nil:
		choice, _ := s.monthlyChoice()
		choice, _ = monthlyFor(choice, c.token.Has)
		err = s.sendMonth(w, r, m, choice)
	}
	if err != nil {
		s.Logf("api: monthly file: %v", err)
		apiFail(w, r, http.StatusInternalServerError, "internal", "le dossier n'a pas pu être fait")
	}
}
