package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/probe"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/status"
	"github.com/kenyrb974/cairn/internal/store"
)

// Checks: addresses that Cairn contacts every minute, as a customer would.
// Only who may change the settings chooses them: a check tells whether a
// port of the local network is open.

const (
	checksPath  = "/reseau/surveillance"
	checkTarget = "check:" // of a component of the status page, and of the measures kept
)

func (s *Server) checkRoutes(mux *http.ServeMux) {
	form := func(h http.HandlerFunc) http.HandlerFunc { return s.writer(store.PermSettings, s.withSettings(h)) }
	mux.HandleFunc("GET "+checksPath, s.space(store.PermNetwork, s.withSettings(s.checksPage)))
	mux.HandleFunc("GET "+checksPath+"/nouveau", form(s.checkForm))
	mux.HandleFunc("POST "+checksPath+"/nouveau", form(s.checkSave))
	mux.HandleFunc("GET "+checksPath+"/{id}", form(s.checkForm))
	mux.HandleFunc("POST "+checksPath+"/{id}", form(s.checkSave))
	mux.HandleFunc("POST "+checksPath+"/{id}/retirer", form(s.checkRemove))
}

// checks is the runner, shared by the loop and the pages.
func (s *Server) checks() *probe.Runner {
	s.checksOnce.Do(func() {
		p := s.Prober
		if p == nil {
			p = &probe.Net{}
		}
		s.checker = &probe.Runner{Prober: p, Now: s.Now, Checks: func() []probe.Check {
			if s.Settings == nil {
				return nil
			}
			var out []probe.Check
			for _, c := range s.Settings.State().Checks {
				out = append(out, c.Check)
			}
			return out
		}}
	})
	return s.checker
}

// checkStates gives the state of each check for the status page.
func (s *Server) checkStates() map[string]status.State {
	out := map[string]status.State{}
	for id, r := range s.checks().Results() {
		out[checkTarget+id] = r.State
	}
	return out
}

// WatchChecks looks at the addresses every minute until ctx is done.
func (s *Server) WatchChecks(ctx context.Context) {
	t := time.NewTicker(probe.Every)
	defer t.Stop()
	for {
		s.lookAtChecks(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) lookAtChecks(ctx context.Context) {
	defer func() {
		if v := recover(); v != nil {
			s.Logf("surveillance : erreur interne : %v\n%s", v, debug.Stack())
		}
	}()
	s.checks().Round(ctx)
	if ctx.Err() != nil {
		return
	}
	c, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if st, ok := s.statusStore(); ok {
		if err := status.Record(c, st, s.checkStates(), s.Now()); err != nil && ctx.Err() == nil {
			s.Logf("surveillance : mesure non enregistrée : %v", err)
		}
		took := map[string]time.Duration{}
		for id, r := range s.checks().Results() {
			if r.OK {
				took[checkTarget+id] = r.Took
			}
		}
		if err := st.AddTimes(c, took, s.Now()); err != nil && ctx.Err() == nil {
			s.Logf("surveillance : temps de réponse non enregistré : %v", err)
		}
	}
	s.alertChecks(c)
}

// alertChecks tells the channels what went down or came back. Nothing
// starts during a maintenance that covers the check.
func (s *Server) alertChecks(ctx context.Context) {
	if !s.Alerts.Enabled() || s.Settings == nil {
		return
	}
	planned := map[string]bool{}
	if st, ok := s.statusStore(); ok {
		components, notices, _, err := s.statusInputs(ctx, st)
		if err != nil {
			if ctx.Err() == nil {
				s.Logf("surveillance : %v", err)
			}
			return // not knowing, say nothing: the next minute will
		}
		now := s.Now()
		for _, c := range components {
			planned[c.Target] = planned[c.Target] || slices.ContainsFunc(notices, func(n status.Notice) bool {
				return n.Kind == status.KindMaintenance && n.Phase(now) == status.Active && slices.Contains(n.Components, c.ID)
			})
		}
	}
	results, st := s.checks().Results(), s.Settings.State()
	current := map[string]string{}
	for _, c := range st.Checks {
		if r := results[c.ID]; r.State == status.Down && !planned[checkTarget+c.ID] {
			current[c.ID] = fmt.Sprintf("%s (%s) : %s", c.Name, checkWhat(c.Check), checkReason(r.Reading))
		}
	}
	s.Alerts.Checks(ctx, current, func(id string) (over, tell bool) {
		if _, ok := st.Check(id); !ok {
			return true, false
		}
		r := results[id].State
		up := r == status.Operational || r == status.Degraded
		return up, up
	})
}

var checkReasons = map[string]string{
	probe.ReasonDNS:      "ce nom ne donne aucune réponse DNS",
	probe.ReasonRefused:  "connexion refusée, rien n'écoute là",
	probe.ReasonTimeout:  "pas de réponse en 10 secondes",
	probe.ReasonTLS:      "certificat ou chiffrement refusé",
	probe.ReasonContent:  "le texte attendu n'est pas dans la page",
	probe.ReasonAnswer:   "la réponse DNS attendue n'y est pas",
	probe.ReasonAddress:  "adresse que Cairn ne contacte jamais",
	probe.ReasonRedirect: "trop de redirections",
	probe.ReasonOther:    "connexion impossible",
	probe.ReasonOffline:  "Cairn lui-même n'a plus Internet : rien n'est mesuré",
}

func checkReason(r probe.Reading) string {
	if r.Reason == probe.ReasonStatus {
		return fmt.Sprintf("réponse HTTP %d", r.Code)
	}
	return checkReasons[r.Reason]
}

func checkWhat(c probe.Check) string {
	if c.Kind == probe.KindDNS {
		return "DNS " + c.Record + " " + c.Target
	}
	return c.Target
}

type checkRow struct {
	settings.Check
	What    string
	State   status.State
	Reason  string
	Code    int // HTTP, when it is the reason
	Took    int // ms, 0: no answer
	Since   time.Time
	Uptime  string
	Waiting bool // a first failure, to be confirmed
}

type checksData struct {
	Rows    []checkRow
	Channel bool // an alert channel takes these messages
	Write   bool
	Kinds   []checkKind
}

type checkKind struct{ Kind, Label, Desc string }

var checkKinds = []checkKind{
	{probe.KindHTTP, "Page web (HTTP)", "La page répond, avec le bon code et le bon texte."},
	{probe.KindTCP, "Port (TCP)", "Quelque chose répond sur ce port : serveur de jeu Minecraft, SSH, base de données."},
	{probe.KindDNS, "Nom (DNS)", "Le nom donne une réponse, et la bonne si tu l'écris."},
}

func (s *Server) checksPage(w http.ResponseWriter, r *http.Request) {
	_, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	state := s.Settings.State()
	d := checksData{Write: viewerOf(r).CanWrite(store.PermSettings), Kinds: checkKinds}
	d.Channel = s.Alerts.Listening(alert.KindCheck)
	var periods []status.Period
	if st, ok := s.statusStore(); ok && len(state.Checks) > 0 {
		if periods, err = st.Periods(r.Context(), s.Now().AddDate(0, 0, -statusDays-1)); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	results := s.checks().Results()
	for _, c := range state.Checks {
		x, seen := results[c.ID]
		row := checkRow{Check: c, What: checkWhat(c.Check), State: status.Unknown, Uptime: uptimeLabel(status.Days(periods, checkTarget+c.ID, statusDays, s.Now(), s.Loc))}
		if seen {
			row.State, row.Since = x.State, x.Since
			if x.OK {
				row.Took = max(1, int(x.Took.Milliseconds()))
			} else {
				if row.Reason = checkReasons[x.Reason]; x.Reason == probe.ReasonStatus {
					row.Code = x.Code
				}
				row.Waiting = x.State != status.Down && x.Reason != probe.ReasonOffline
			}
		}
		d.Rows = append(d.Rows, row)
	}
	slices.SortStableFunc(d.Rows, func(a, b checkRow) int {
		down := func(x checkRow) int {
			if x.State == status.Down {
				return 0
			}
			return 1
		}
		return down(a) - down(b)
	})
	s.render(w, r, http.StatusOK, "checks", view{Title: "Surveillance", Nav: "checks", Snapshot: snap, Crumbs: []crumb{{"Domaines et réseau", "/reseau"}}, Data: d})
}

type checkFormData struct {
	settings.Check
	Path    string // where the form goes
	Kind    checkKind
	Records []option
	Error   string
}

func (s *Server) showCheckForm(w http.ResponseWriter, r *http.Request, code int, c settings.Check, problem string) {
	i := slices.IndexFunc(checkKinds, func(k checkKind) bool { return k.Kind == c.Kind })
	if i < 0 {
		s.notFound(w, r)
		return
	}
	d := checkFormData{Check: c, Path: checksPath + "/nouveau", Kind: checkKinds[i], Error: problem}
	title := "Nouvelle surveillance"
	if c.ID != "" {
		d.Path, title = checksPath+"/"+url.PathEscape(c.ID), c.Name
	}
	for _, x := range probe.Records {
		d.Records = append(d.Records, option{Value: x, Label: x, Selected: x == c.Record})
	}
	_, snap, _ := s.loadInventory(r.Context())
	s.render(w, r, code, "check_form", view{Title: title, Nav: "checks", Snapshot: snap, Crumbs: []crumb{{"Surveillance", checksPath}}, Data: d})
}

// checkOf finds the check of the address, a new one without ID.
func (s *Server) checkOf(w http.ResponseWriter, r *http.Request) (settings.Check, bool) {
	id := r.PathValue("id")
	if id == "" {
		return settings.Check{Check: probe.Check{Kind: r.FormValue("type")}}, true
	}
	c, ok := s.Settings.State().Check(id)
	if !ok {
		s.notFound(w, r)
	}
	return c, ok
}

func (s *Server) checkForm(w http.ResponseWriter, r *http.Request) {
	if c, ok := s.checkOf(w, r); ok {
		s.showCheckForm(w, r, http.StatusOK, c, "")
	}
}

func (s *Server) checkSave(w http.ResponseWriter, r *http.Request) {
	c, ok := s.checkOf(w, r)
	if !ok {
		return
	}
	number := func(name string) int {
		raw := strings.TrimSpace(r.PostFormValue(name))
		if raw == "" {
			return 0
		}
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
		return -1 // refused by Clean
	}
	c.Check = probe.Check{ID: c.ID, Kind: c.Kind, Name: r.PostFormValue("name"), Target: r.PostFormValue("target"), Status: number("status"), Contains: r.PostFormValue("contains"),
		Record: r.PostFormValue("record"), Answer: r.PostFormValue("answer"), Resolver: r.PostFormValue("resolver"), SlowMS: number("slow")}
	c.Meta.Version = formVersion(r)
	if err := c.Clean(); err != nil {
		s.showCheckForm(w, r, http.StatusUnprocessableEntity, c, err.Error())
		return
	}
	s.changeSetting(w, r, "settings.check", checkTarget+firstNonEmpty(c.ID, "new"), checkWhat(c.Check), "Surveillance enregistrée. Premier résultat dans une minute au plus.", checksPath, false, func(ctx context.Context, actor string) error {
		return s.Settings.SaveCheck(ctx, c.Check, c.Meta.Version, actor)
	})
}

func (s *Server) checkRemove(w http.ResponseWriter, r *http.Request) {
	c, ok := s.checkOf(w, r)
	if !ok {
		return
	}
	if st, ok := s.statusStore(); ok {
		list, err := componentsInUse(r.Context(), st)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if slices.ContainsFunc(list, func(x status.Component) bool { return x.Target == checkTarget+c.ID }) {
			s.settingsRefused(w, r, "La page de statut s'en sert : change d'abord ce que vérifie le composant.", checksPath)
			return
		}
	}
	s.changeSetting(w, r, "settings.check", checkTarget+c.ID, "removed", "Surveillance retirée.", checksPath, false, func(ctx context.Context, _ string) error {
		return s.Settings.RemoveCheck(ctx, c.ID)
	})
}
