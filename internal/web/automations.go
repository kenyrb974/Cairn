package web

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/automate"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

const (
	automationsPath       = "/systeme/automatisations"
	automationHistoryPath = automationsPath + "/historique"
)

func (s *Server) automationRoutes(mux *http.ServeMux) {
	const p = store.PermAutomations
	mux.HandleFunc("GET "+automationsPath, s.space(p, s.automations))
	mux.HandleFunc("GET "+automationHistoryPath, s.space(p, s.automationHistory))
	mux.HandleFunc("GET "+automationsPath+"/nouvelle", s.writer(p, s.automationForm))
	mux.HandleFunc("POST "+automationsPath+"/nouvelle", s.writer(p, s.automationSave))
	mux.HandleFunc("GET "+automationsPath+"/regles/{id}", s.writer(p, s.automationForm))
	mux.HandleFunc("POST "+automationsPath+"/regles/{id}", s.writer(p, s.automationSave))
	mux.HandleFunc("POST "+automationsPath+"/regles/{id}/mode", s.writer(p, s.automationMode))
	mux.HandleFunc("POST "+automationsPath+"/suites/{id}/arreter", s.writer(p, s.flowStop))
	mux.HandleFunc("POST "+automationsPath+"/regles/{id}/retirer", s.writer(p, s.automationRemove))
}

var modeLabels = map[automate.Mode][2]string{ // label, tone
	automate.On:      {"Active", "ok"},
	automate.Observe: {"Observe seulement", "info"},
	automate.Off:     {"En pause", "muted"},
}

var runLabels = map[automate.Status][2]string{
	automate.Pending:  {"Envoi en cours", "info"},
	automate.Sent:     {"Envoyé", "ok"},
	automate.Partial:  {"Envoyé en partie", "warn"},
	automate.Failed:   {"Non envoyé", "bad"},
	automate.Observed: {"Observé, rien envoyé", "info"},
	automate.Held:     {"Retenu : plus de 12 messages en une heure", "warn"},
}

type automationRow struct {
	ID, Name    string
	When        string
	Conditions  []string
	Conds       []condText
	Any         bool
	Channels    []string // empty: all of them
	Runbook     string   // its title
	Then, Else  []stepRow
	RunbookGone bool // it was deleted
	Label, Tone string
	Mode        automate.Mode
	Last        time.Time
	Version     int
}

type runRow struct {
	automate.Run
	Label, Tone string
	To          []string
	NoChannel   bool
}

type triggerGroup struct {
	Label string
	List  []automate.Trigger
}

type automationsData struct {
	Rules    []automationRow
	Hidden   int // rules about areas this account does not read
	Groups   []triggerGroup
	Models   []automate.Model
	Hints    []ruleHint // what would have been useful
	Runs     []runRow
	Flows    []flowRow
	Channels bool // at least one alert channel works
	Measured bool
	Reads    bool
	Filter   string // history: name of the rule
}

// automationStore answers the page when Cairn cannot apply rules.
func (s *Server) automationStore(w http.ResponseWriter, r *http.Request) (automate.Store, bool) {
	if s.Automations == nil {
		s.render(w, r, http.StatusServiceUnavailable, "error", view{Title: "Automatisations", Nav: "automations", Data: errorData{
			Message: "Les automatisations ne sont pas disponibles sur cette console."}})
		return nil, false
	}
	return s.Automations.Store, true
}

// maySee: a rule tells what its trigger watches, so it asks for that area.
func maySee(v *viewer, trigger string) bool {
	t, ok := automate.TriggerByID(trigger)
	return !ok || v.CanRead(t.Perm)
}

// maySeeRule also counts the areas of its conditions.
func maySeeRule(v *viewer, r automate.Rule) bool {
	return !slices.ContainsFunc(r.Perms(), func(p string) bool { return !v.CanRead(p) })
}

func (s *Server) triggerGroups(v *viewer) []triggerGroup {
	var out []triggerGroup
	for _, t := range automate.Triggers {
		if !s.Automations.Offered(t) || !v.CanRead(t.Perm) {
			continue
		}
		if len(out) == 0 || out[len(out)-1].Label != t.Group {
			out = append(out, triggerGroup{Label: t.Group})
		}
		g := &out[len(out)-1]
		g.List = append(g.List, t)
	}
	return out
}

var dayNames = []string{"dimanche", "lundi", "mardi", "mercredi", "jeudi", "vendredi", "samedi"}

var severityNames = map[string]string{"high": "Critique", "medium": "Moyenne", "low": "Faible", "info": "Info"}

func conditions(r automate.Rule, t automate.Trigger, name func(string) string) []string {
	var out []string
	if t.Counts() {
		out = append(out, fmt.Sprintf("Au moins %s fois en 24 h", strconv.FormatFloat(r.Threshold, 'f', -1, 64)))
	} else if t.Threshold() {
		out = append(out, fmt.Sprintf("Seuil : %s", strings.Replace(strconv.FormatFloat(r.Threshold, 'f', -1, 64), ".", ",", 1)+" "+t.Unit))
	}
	if r.Minutes > 0 {
		out = append(out, fmt.Sprintf("Depuis au moins %d min", r.Minutes))
	}
	if r.Target != "" {
		out = append(out, fmt.Sprintf("Seulement %s", name(r.Target)))
	}
	if r.NameHas != "" {
		out = append(out, fmt.Sprintf("Contient « %s »", r.NameHas))
	}
	if r.Severity != "" {
		out = append(out, fmt.Sprintf("Gravité au moins : %s", severityNames[r.Severity]))
	}
	if r.From != "" {
		out = append(out, fmt.Sprintf("Entre %s et %s", r.From, r.To))
	}
	if len(r.Days) > 0 {
		out = append(out, "Certains jours seulement")
	}
	return out
}

// condText is a condition in words.
type condText struct{ Label, Value string }

func condTexts(r automate.Rule) []condText {
	var out []condText
	for _, c := range r.Conds {
		k, _ := automate.CondKindByID(c.Kind)
		x := condText{Label: k.Label, Value: c.Value}
		switch {
		case k.Value == automate.TextValue:
			x.Value = "« " + c.Value + " »"
		case k.Unit != "":
			x.Value += " " + k.Unit
		}
		out = append(out, x)
	}
	return out
}

func (s *Server) automationsView(r *http.Request, title string, data any, crumbs ...crumb) view {
	_, snap, _ := s.loadInventory(r.Context())
	if title != "Automatisations" {
		crumbs = append([]crumb{{"Automatisations", automationsPath}}, crumbs...)
	}
	return view{Title: title, Nav: "automations", Snapshot: snap, Crumbs: crumbs, Data: data}
}

// runbookTitles are the runbooks a rule may open, by ID; nil when this
// account may not follow one.
func (s *Server) runbookTitles(r *http.Request) (map[string]string, error) {
	rs := s.runbookStore()
	if rs == nil || !viewerOf(r).CanWrite(store.PermRunbooks) {
		return nil, nil
	}
	list, err := rs.Runbooks(r.Context())
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, x := range list {
		out[x.ID] = x.Title
	}
	return out, nil
}

func (s *Server) runRows(ctx context.Context, v *viewer, rule string, limit int) ([]runRow, error) {
	runs, err := s.Automations.Store.AutomationRuns(ctx, rule, "", limit)
	if err != nil {
		return nil, err
	}
	rules, err := s.Automations.Store.AutomationRules(ctx)
	if err != nil {
		return nil, err
	}
	hidden := map[string]bool{}
	for _, r := range rules {
		hidden[r.ID] = !maySeeRule(v, r)
	}
	var out []runRow
	for _, run := range runs {
		if !maySee(v, run.Trigger) || hidden[run.Rule] {
			continue
		}
		l := runLabels[run.Status]
		row := runRow{Run: run, Label: l[0], Tone: l[1], To: run.SentTo}
		row.NoChannel = run.Status == automate.Failed && len(run.Left)+len(run.SentTo) == 0
		out = append(out, row)
	}
	return out, nil
}

func (s *Server) automations(w http.ResponseWriter, r *http.Request) {
	st, ok := s.automationStore(w, r)
	if !ok {
		return
	}
	v := viewerOf(r)
	rules, err := st.AutomationRules(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := automationsData{Groups: s.triggerGroups(v), Channels: len(s.Automations.Channels()) > 0, Measured: s.Automations.Samples != nil,
		Reads: s.Settings == nil || s.Settings.State().Tasks.SavesInventory()}
	for _, m := range automate.Models {
		if t, _ := automate.TriggerByID(m.Rule.Trigger); s.Automations.Offered(t) && maySeeRule(v, m.Rule) {
			d.Models = append(d.Models, m)
		}
	}
	name := func(ref string) string { return ref }
	inv, _, err := s.loadInventory(r.Context())
	if err == nil {
		name = automate.Names(inv)
	}
	works, err := s.extensionWorks(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	books, err := s.runbookTitles(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for _, x := range rules {
		if !maySeeRule(v, x) {
			d.Hidden++
			continue
		}
		t, _ := automate.TriggerByID(x.Trigger)
		l := modeLabels[x.Mode]
		row := automationRow{ID: x.ID, Name: x.Name, When: t.Label, Conditions: conditions(x, t, name), Conds: condTexts(x), Any: x.Any, Then: s.stepRows(x.Then, "", inv, works), Else: s.stepRows(x.Else, "", inv, works), Channels: x.Channels,
			Label: l[0], Tone: l[1], Mode: x.Mode, Version: x.Version}
		if x.Runbook != "" && books != nil {
			row.Runbook = books[x.Runbook]
			row.RunbookGone = row.Runbook == ""
		}
		last, err := st.AutomationRuns(r.Context(), x.ID, "", 1)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if len(last) > 0 {
			row.Last = last[0].At
		}
		d.Rules = append(d.Rules, row)
	}
	if v.CanWrite(store.PermAutomations) {
		if d.Hints, err = s.ruleHints(r, rules, inv); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if d.Runs, err = s.runRows(r.Context(), v, "", 10); err != nil {
		s.fail(w, r, err)
		return
	}
	if d.Flows, err = s.flowRows(r.Context(), v, "", 10); err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "automations", s.automationsView(r, "Automatisations", d))
}

func (s *Server) automationHistory(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.automationStore(w, r); !ok {
		return
	}
	id := r.URL.Query().Get("regle")
	runs, err := s.runRows(r.Context(), viewerOf(r), id, 200)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	flows, err := s.flowRows(r.Context(), viewerOf(r), id, 100)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := automationsData{Runs: runs, Flows: flows}
	if id != "" && len(runs) > 0 {
		d.Filter = runs[0].RuleName
	}
	s.render(w, r, http.StatusOK, "automation_history", s.automationsView(r, "Historique des automatisations", d))
}

// --- form ----------------------------------------------------------------------

type dayChoice struct {
	N       int
	Label   string
	Checked bool
}

type channelChoice struct {
	Name    string
	Checked bool
	Gone    bool // named by the rule, no longer set
}

type automationFormData struct {
	Rule       automate.Rule
	Trigger    automate.Trigger
	Threshold  string // as typed
	New        bool
	Targets    []option
	Severities []option
	Conds      []condChoice // those of the rule, then an empty one
	MoreConds  bool
	condRows   int // lines wanted, empty ones included
	Repeats    []option
	Days       []dayChoice
	Channels   []channelChoice
	Lines      int // messages it may hold, for the hint
	Runbooks   []option
	Own        bool
	OwnUsage   bool // Cairn already watches this value of the machines
	Measured   bool // the trigger reads the measures
	Action     string
	Error      string
	Preview    *automate.Preview
	Sample     string
	Branches   []branchForm
	Plans      []planRow
	Mark       string // of the steps just tried
	MustTry    bool   // refused until its trial is seen
	Admin      bool
}

type condChoice struct {
	Kind, Value string
	Groups      []condGroup
}

type condGroup struct {
	Label string
	List  []automate.CondKind
}

// condGroups are the conditions this account may use with a trigger.
func condGroups(v *viewer, t automate.Trigger) []condGroup {
	var out []condGroup
	for _, k := range automate.CondKinds {
		if !k.Fits(t) || k.Perm != "" && !v.CanRead(k.Perm) {
			continue
		}
		if len(out) == 0 || out[len(out)-1].Label != k.Group {
			out = append(out, condGroup{Label: k.Group})
		}
		g := &out[len(out)-1]
		g.List = append(g.List, k)
	}
	return out
}

// usageTriggers are the triggers on what Cairn watches by itself too.
var usageTriggers = map[string]string{"machine_cpu": metrics.CPUHigh, "machine_memory": metrics.MemoryHigh, "machine_disk": metrics.DiskHigh,
	"machine_temperature": metrics.CPUHot, "machine_disk_temperature": metrics.DiskHot}

// automationOf reads the rule of the address, or a new one: from the model
// ?modele=, as a copy of ?copie=, or with the defaults of the trigger ?quand=.
func (s *Server) automationOf(r *http.Request, st automate.Store) (automate.Rule, automate.Trigger, error) {
	id := r.PathValue("id")
	if q := r.URL.Query(); id == "" && q.Get("modele") != "" {
		x, _ := automate.ModelByID(q.Get("modele"))
		t, ok := automate.TriggerByID(x.Trigger)
		if !ok || !s.Automations.Offered(t) || !maySeeRule(viewerOf(r), x) {
			return x, t, store.ErrNotFound
		}
		x, err := s.aimed(r, x, t)
		return x, t, err
	} else if id == "" && q.Get("copie") != "" {
		x, t, err := s.automationByID(r, st, q.Get("copie"))
		x.ID, x.Version, x.Name = "", 0, truncate("Copie de "+x.Name, 80)
		return x, t, err
	}
	if id == "" {
		t, ok := automate.TriggerByID(r.FormValue("quand"))
		if !ok || !s.Automations.Offered(t) || !viewerOf(r).CanRead(t.Perm) {
			return automate.Rule{}, t, store.ErrNotFound
		}
		x, err := s.aimed(r, automate.Rule{Trigger: t.ID, Name: t.Label, Mode: automate.On, Threshold: t.Default, Minutes: t.Minutes, Resolved: !t.Event}, t)
		return x, t, err
	}
	return s.automationByID(r, st, id)
}

func (s *Server) automationByID(r *http.Request, st automate.Store, id string) (automate.Rule, automate.Trigger, error) {
	rules, err := st.AutomationRules(r.Context())
	if err != nil {
		return automate.Rule{}, automate.Trigger{}, err
	}
	for _, x := range rules {
		if t, ok := automate.TriggerByID(x.Trigger); ok && x.ID == id && maySeeRule(viewerOf(r), x) {
			return x, t, nil
		}
	}
	return automate.Rule{}, automate.Trigger{}, store.ErrNotFound
}

func (s *Server) automationForm(w http.ResponseWriter, r *http.Request) {
	st, ok := s.automationStore(w, r)
	if !ok {
		return
	}
	if r.PathValue("id") == "" && r.URL.RawQuery == "" {
		http.Redirect(w, r, automationsPath+"#ajouter", http.StatusSeeOther)
		return
	}
	rule, t, err := s.automationOf(r, st)
	if err != nil {
		s.automationMissing(w, r, err)
		return
	}
	s.renderAutomation(w, r, http.StatusOK, automationFormData{Rule: rule, Trigger: t, Threshold: decimal(rule.Threshold)})
}

func (s *Server) automationMissing(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	s.fail(w, r, err)
}

func decimal(v float64) string {
	return strings.Replace(strconv.FormatFloat(v, 'f', -1, 64), ".", ",", 1)
}

func (s *Server) renderAutomation(w http.ResponseWriter, r *http.Request, status int, d automationFormData) {
	x := d.Rule
	d.New, d.Action = x.ID == "", r.URL.Path
	if !d.Trigger.Event {
		objects, err := s.Automations.Objects(r.Context(), d.Trigger)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		found := x.Target == ""
		for _, o := range objects {
			found = found || o.Ref == x.Target
			d.Targets = append(d.Targets, option{Value: o.Ref, Label: o.Name, Selected: o.Ref == x.Target})
		}
		if !found {
			d.Targets = append(d.Targets, option{Value: x.Target, Label: x.Target, Selected: true})
		}
	}
	groups := condGroups(viewerOf(r), d.Trigger)
	for _, c := range x.Conds {
		d.Conds = append(d.Conds, condChoice{c.Kind, c.Value, groups})
	}
	for len(d.Conds) < min(max(d.condRows, len(x.Conds)+1), automate.MaxConds) {
		d.Conds = append(d.Conds, condChoice{Groups: groups})
	}
	d.MoreConds = len(d.Conds) < automate.MaxConds
	for _, sev := range automate.Severities[:3] {
		d.Severities = append(d.Severities, option{Value: sev, Label: severityNames[sev], Selected: sev == x.Severity})
	}
	for _, h := range []int{0, 1, 6, 24} {
		label := map[int]string{0: "Jamais", 1: "Toutes les heures", 6: "Toutes les 6 heures", 24: "Tous les jours"}[h]
		d.Repeats = append(d.Repeats, option{Value: strconv.Itoa(h), Label: label, Selected: h == x.Repeat})
	}
	for _, n := range []int{1, 2, 3, 4, 5, 6, 0} {
		d.Days = append(d.Days, dayChoice{n, dayNames[n], len(x.Days) == 0 || slices.Contains(x.Days, n)})
	}
	channels := s.Automations.Channels()
	for _, c := range channels {
		d.Channels = append(d.Channels, channelChoice{Name: c, Checked: slices.Contains(x.Channels, c)})
	}
	for _, c := range x.Channels {
		if !slices.Contains(channels, c) {
			d.Channels = append(d.Channels, channelChoice{Name: c, Checked: true, Gone: true})
		}
	}
	books, err := s.runbookTitles(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if books != nil {
		d.Runbooks = []option{{Label: "Aucune", Selected: x.Runbook == ""}}
		ids := slices.SortedFunc(maps.Keys(books), func(a, b string) int { return cmp.Or(strings.Compare(books[a], books[b]), strings.Compare(a, b)) })
		for _, id := range ids {
			d.Runbooks = append(d.Runbooks, option{Value: id, Label: books[id], Selected: id == x.Runbook})
		}
	}
	if d.Branches, err = s.branches(r, x, d.Trigger); err != nil {
		s.fail(w, r, err)
		return
	}
	d.Admin = viewerOf(r).CanWrite(store.PermSettings)
	// Alerts that Cairn sends by itself for the same thing.
	d.Own = d.Trigger.ID == "source_down" || d.Trigger.Severity
	d.Measured = d.Trigger.Metric != ""
	if what := usageTriggers[d.Trigger.ID]; what != "" {
		d.OwnUsage = s.usageLimits().All.Of(what) > 0
	}
	if p := d.Preview; p != nil && p.Message != nil {
		if t := books[x.Runbook]; t != "" {
			p.Message.Lines = append(p.Message.Lines, "Procédure à suivre dans Cairn : "+t)
		}
		d.Sample = messageText(*p.Message)
	}
	title := "Nouvelle automatisation"
	if !d.New {
		title = "Régler une automatisation"
	}
	s.render(w, r, status, "automation_form", s.automationsView(r, title, d))
}

// automationSave saves the form, or tries it without any effect.
func (s *Server) automationSave(w http.ResponseWriter, r *http.Request) {
	st, ok := s.automationStore(w, r)
	if !ok {
		return
	}
	x, t, err := s.automationOf(r, st)
	if err != nil {
		s.automationMissing(w, r, err)
		return
	}
	v := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
	bad, orphan := false, false
	num := func(k string) int {
		if v(k) == "" {
			return 0
		}
		n, err := strconv.Atoi(v(k))
		if err != nil {
			bad = true
		}
		return n
	}
	x.Name, x.Mode, x.Note = v("name"), automate.Mode(v("mode")), v("note")
	x.Minutes, x.Repeat, x.Target, x.Resolved = num("minutes"), num("repeat"), v("target"), v("resolved") != ""
	x.NameHas, x.Severity, x.From, x.To = v("name_has"), v("severity"), v("from"), v("to")
	x.Version = formVersion(r)
	x.Threshold = 0
	if t.Threshold() {
		x.Threshold, _ = strconv.ParseFloat(strings.Replace(v("threshold"), ",", ".", 1), 64)
	}
	x.Days = nil
	for _, d := range r.PostForm["day"] {
		n, err := strconv.Atoi(d)
		bad = bad || err != nil
		x.Days = append(x.Days, n)
	}
	x.Conds, x.Any = nil, v("cond_any") != ""
	values := r.PostForm["cond_value"]
	for i, k := range r.PostForm["cond"] {
		c := automate.Cond{Kind: k}
		if i < len(values) {
			c.Value = strings.TrimSpace(values[i])
		}
		if k != "" {
			x.Conds = append(x.Conds, c)
		} else if c.Value != "" {
			orphan = true
		}
	}
	var thenChanged, elseChanged bool
	x.Then, thenChanged = postedSteps(r, "then")
	x.Else, elseChanged = postedSteps(r, "else")
	x.Pause, x.PerDay = num("pause"), num("per_day")
	d := automationFormData{Trigger: t, Threshold: v("threshold")}
	refuse := func(msg string) {
		d.Rule, d.Error = x, msg
		s.renderAutomation(w, r, http.StatusUnprocessableEntity, d)
	}
	books, err := s.runbookTitles(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if books != nil { // else the form did not show it: it stays
		if x.Runbook = v("runbook"); x.Runbook != "" && books[x.Runbook] == "" {
			x.Runbook = ""
			refuse("Cette procédure n'existe plus : choisis-en une autre, ou aucune.")
			return
		}
	}
	x.Channels = nil
	if v("where") == "some" {
		known := s.Automations.Channels()
		for _, c := range r.PostForm["channel"] {
			if slices.Contains(known, c) && !slices.Contains(x.Channels, c) {
				x.Channels = append(x.Channels, c)
			}
		}
		if len(x.Channels) == 0 {
			refuse("Choisis au moins un endroit où écrire, ou « Partout ».")
			return
		}
	}
	if v("more") != "" { // one more line, nothing else
		d.Rule, d.condRows = x, len(r.PostForm["cond"])+1
		s.renderAutomation(w, r, http.StatusOK, d)
		return
	}
	if thenChanged || elseChanged {
		d.Rule = x
		s.renderAutomation(w, r, http.StatusOK, d)
		return
	}
	if orphan {
		refuse("Choisis la condition qui va avec la valeur écrite, ou efface la valeur.")
		return
	}
	if bad {
		refuse("Un des nombres est invalide.")
		return
	}
	if len(r.PostForm["day"]) == 0 {
		refuse("Choisis au moins un jour.")
		return
	}
	if err := x.Check(); err != nil {
		refuse(err.Error())
		return
	}
	if !maySeeRule(viewerOf(r), x) {
		refuse(automate.ErrCond.Error())
		return
	}
	if msg, err := s.refuseSteps(r, x); err != nil {
		s.fail(w, r, err)
		return
	} else if msg != "" {
		refuse(msg)
		return
	}
	mark := stepsMark(x)
	x.Tried = v("tried") == mark
	d.MustTry = v("try") == "" && x.Mode == automate.On && x.Auto() && !x.Tried
	if v("try") != "" || d.MustTry {
		history, _ := s.Store.(store.InventoryHistory)
		p, err := s.Automations.Preview(r.Context(), x, history, func(old, now *core.Inventory) []protocol.Event { return extension.Diff(old, now) })
		if err != nil {
			s.fail(w, r, err)
			return
		}
		d.Rule, d.Preview, d.Plans, d.Mark = x, &p, s.planRows(r.Context(), p.Plans), mark
		s.renderAutomation(w, r, http.StatusOK, d)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	actor := viewerOf(r).Name()
	act, done := "automation.change", "Automatisation enregistrée."
	if x.ID == "" {
		rules, err := st.AutomationRules(ctx)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if len(rules) >= automate.MaxRules {
			refuse(automate.ErrTooMany.Error())
			return
		}
		x.ID, x.Version = randomToken()[:16], 0
		act, done = "automation.create", "Automatisation créée."
	}
	x.UpdatedAt, x.UpdatedBy = s.Now().UTC(), actor
	created := act == "automation.create"
	err = s.audited(ctx, actor, act, "automation:"+x.ID, truncate(x.Name+" ("+x.Trigger+", "+string(x.Mode)+")", 200), func() error {
		return st.SaveAutomationRule(ctx, x)
	})
	if err != nil {
		if created {
			x.ID = ""
		}
		refuse(s.settingError(err))
		return
	}
	s.Automations.Wake()
	s.notify(r, &flash{Tone: "ok", Title: done})
	http.Redirect(w, r, automationsPath, http.StatusSeeOther)
}

// messageText shows a message as the channels write it.
func messageText(m automate.Message) string {
	return m.Title + "\n• " + strings.Join(m.Lines, "\n• ")
}

func (s *Server) automationChange(w http.ResponseWriter, r *http.Request, act, done string, change func(ctx context.Context, st automate.Store, x automate.Rule, actor string) error) {
	st, ok := s.automationStore(w, r)
	if !ok {
		return
	}
	x, _, err := s.automationOf(r, st)
	if err != nil {
		s.automationMissing(w, r, err)
		return
	}
	s.changeSetting(w, r, act, "automation:"+x.ID, truncate(x.Name, 200), done, automationsPath, false, func(ctx context.Context, actor string) error {
		err := change(ctx, st, x, actor)
		s.Automations.Wake()
		return err
	})
}

func (s *Server) automationMode(w http.ResponseWriter, r *http.Request) {
	act, done, mode := "automation.pause", "Automatisation en pause : elle ne regarde plus rien.", automate.Off
	if r.PostFormValue("on") != "" {
		act, done, mode = "automation.resume", "Automatisation active.", automate.On
	}
	if mode == automate.On {
		st, ok := s.automationStore(w, r)
		if !ok {
			return
		}
		x, _, err := s.automationOf(r, st)
		if err != nil {
			s.automationMissing(w, r, err)
			return
		}
		msg, err := s.refuseSteps(r, x)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if msg == "" && x.Auto() && !x.Tried {
			msg = "Regarde d'abord ce qu'elle ferait : choisis « Active » ici, puis enregistre."
		}
		if msg != "" {
			s.notify(r, &flash{Tone: "warn", Title: msg})
			http.Redirect(w, r, automationsPath+"/regles/"+x.ID, http.StatusSeeOther)
			return
		}
	}
	s.automationChange(w, r, act, done, func(ctx context.Context, st automate.Store, x automate.Rule, actor string) error {
		x.Mode, x.Version, x.UpdatedAt, x.UpdatedBy = mode, formVersion(r), s.Now().UTC(), actor
		return st.SaveAutomationRule(ctx, x)
	})
}

func (s *Server) automationRemove(w http.ResponseWriter, r *http.Request) {
	s.automationChange(w, r, "automation.remove", "Automatisation retirée. Son historique reste visible.", func(ctx context.Context, st automate.Store, x automate.Rule, _ string) error {
		return st.DeleteAutomationRule(ctx, x.ID)
	})
}

// lineText is where the text of an anomaly starts in a line, or its end
// when the line holds none.
func lineText(line string) int {
	for _, t := range ruleTextFR {
		if strings.HasSuffix(line, t) {
			return len(line) - len(t)
		}
	}
	return len(line)
}
