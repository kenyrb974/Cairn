package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/automate"
	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/internal/turn"
)

const stepServer = "pterodactyl:eu:11"

// withSteps lets the automations act on the fake panel, and measures one
// server of a customer, which is full.
func withSteps(t *testing.T) (*Server, *memory.Store, *fakeSources, http.Handler, *[]string) {
	t.Helper()
	s, st, f, h := liveServer(t)
	s.RestartWatch, s.RestartSettle = 50*time.Millisecond, time.Millisecond
	asking(t, s, st)
	sent := withAutomations(t, s, st)
	s.Automations.Metrics = automate.UsageMetrics
	s.Automations.Samples = func(context.Context) ([]automate.Sample, error) {
		return []automate.Sample{{Ref: stepServer, Name: "alice-smp", Metric: "server_memory_percent", Value: 99, At: s.Now(), Server: true}}, nil
	}
	s.Running = &extension.Supervisor{Store: st, Now: s.Now, Logf: t.Logf}
	s.Jobs = &jobs.Runner{Store: st, Lock: s.actionLock(), Keys: &turn.Keys{}, Now: s.Now, Logf: t.Logf}
	s.Automations.Actions = s.RuleActions()
	s.RegisterJobs()
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { defer close(ended); s.Jobs.Loop(ctx) }()
	t.Cleanup(func() { stop(); <-ended })
	return s, st, f, h, sent
}

func stepsInput(more url.Values) url.Values {
	return automationInput(func() url.Values {
		in := url.Values{"quand": {"server_memory"}, "name": {"Serveur plein"}, "threshold": {"95"}, "repeat": {"0"},
			"then_count": {"2"}, "then_0_do": {"server.restart"}, "then_0_target": {""}, "then_1_do": {"message"}, "then_1_text": {"C'est reparti"}, "else_count": {"0"}, "pause": {"60"}, "per_day": {"3"}}
		for k, v := range more {
			in[k] = v
		}
		return in
	}())
}

const stepsForm, stepsPost = automationsPath + "/nouvelle?quand=server_memory", automationsPath + "/nouvelle"

var triedRe = regexp.MustCompile(`name="tried" value="([^"]+)"`)

func flowsOf(t *testing.T, st *memory.Store) []automate.Flow {
	t.Helper()
	l, err := st.AutomationFlows(t.Context(), "", "", time.Time{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 500 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("never: " + what)
}

func lastRule(t *testing.T, st *memory.Store) automate.Rule {
	t.Helper()
	rules, _ := st.AutomationRules(t.Context())
	return rules[len(rules)-1]
}

// The steps are put in order without a script.
func TestStepsForm(t *testing.T) {
	_, st, _, h, _ := withSteps(t)
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	_, body := b.post(stepsForm, stepsPost, stepsInput(url.Values{"steps": {"then_add"}, "then_new": {"wait"}}))
	if !strings.Contains(body, `name="then_2_minutes" value="10"`) || !strings.Contains(body, "C&#39;est reparti") || !strings.Contains(body, "Le serveur concerné") {
		t.Error("the step is not added")
	}
	// A browser refuses to send a required list left on an empty value.
	if !strings.Contains(body, `<select name="then_0_target"><option value="">Le serveur concerné`) {
		t.Error("the server of the trigger cannot be chosen")
	}
	if _, body = b.post(stepsForm, stepsPost, stepsInput(url.Values{"steps": {"then_up 1"}})); !strings.Contains(body, `name="then_0_do" value="message"`) || !strings.Contains(body, `name="then_1_do" value="server.restart"`) {
		t.Error("the step is not moved")
	}
	if _, body = b.post(stepsForm, stepsPost, stepsInput(url.Values{"steps": {"then_drop 0"}})); strings.Contains(body, `name="then_0_do" value="server.restart"`) || !strings.Contains(body, `name="then_0_do" value="message"`) {
		t.Error("the step is not removed")
	}
	for _, bad := range []string{"then_drop 9", "then_up 0", "then_drop x", "rm 1"} {
		b.post(stepsForm, stepsPost, stepsInput(url.Values{"steps": {bad}, "then_1_text": {""}}))
	}
	for name, bad := range map[string]url.Values{"suspension alone": {"then_0_do": {"service.suspend"}, "then_0_target": {"clientxcms:main:101"}, "then_0_auto": {"1"}},
		"unknown server": {"then_0_target": {"pterodactyl:eu:999"}}, "unknown work": {"then_0_do": {"job.run"}, "then_0_target": {"org.a.x/rm"}}, "else without condition": {"else_count": {"1"}, "else_0_do": {"message"}, "else_0_text": {"x"}}, "limits": {"per_day": {"500"}}} {
		if res, _ := b.post(stepsForm, stepsPost, stepsInput(bad)); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	if rules, _ := st.AutomationRules(t.Context()); len(rules) != 2 {
		t.Errorf("%d rules", len(rules))
	}
}

// By default a person approves, on the ordinary page, with their own rights.
func TestStepsWithApproval(t *testing.T) {
	s, st, f, h, sent := withSteps(t)
	b, ops, compta := &browser{t: t, h: h}, &browser{t: t, h: h}, &browser{t: t, h: h}
	b.login("keny", testPassword)
	ops.login("ops", testPassword)
	compta.login("compta", testPassword)
	if res, _ := ops.post(stepsForm, stepsPost, stepsInput(nil)); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d", res.StatusCode)
	}
	s.Automations.Pass(t.Context())
	fl := flowsOf(t, st)
	if len(fl) != 1 || fl[0].Steps[0].State != automate.StepAsked || len(f.calls) != 0 {
		t.Fatalf("%+v %v", fl, f.calls)
	}
	id := fl[0].Steps[0].Order
	if _, body := compta.get(proposalsPath); strings.Contains(body, id) {
		t.Error("shown to someone who cannot restart")
	}
	if _, body := ops.get(proposalsPath); !strings.Contains(body, id) || !strings.Contains(body, "Serveur plein") {
		t.Error("the request is not in the list")
	}
	page := "/infra/serveurs/" + url.PathEscape(stepServer) + "/redemarrer"
	if _, body := ops.get(page + "?demande=" + id); !strings.Contains(body, "Demande d'une automatisation") {
		t.Error("the page of the action does not say who asks")
	}
	ops.post(proposalsPath, page, url.Values{"confirm": {"12"}, "demande": {id}})
	if len(f.calls) != 0 {
		t.Fatalf("wrong confirmation: %v", f.calls)
	}
	ops.post(proposalsPath, page, url.Values{"confirm": {"11"}, "demande": {id}})
	if len(f.calls) != 1 {
		t.Fatalf("approved: %v", f.calls)
	}
	*sent = nil
	s.Automations.Pass(t.Context())
	if fl = flowsOf(t, st); fl[0].State != automate.FlowDone || len(*sent) != 1 || !strings.Contains((*sent)[0], "C'est reparti") {
		t.Errorf("%+v, sent %q", fl[0], *sent)
	}
	audit, _ := st.ListAudit(t.Context(), store.AuditFilter{Target: stepServer})
	if !slices.ContainsFunc(audit, func(e store.AuditEvent) bool {
		return e.Actor == "automation:"+lastRule(t, st).ID && e.Action == "proposal.add"
	}) || !slices.ContainsFunc(audit, func(e store.AuditEvent) bool { return e.Actor == "ops" && e.Action == "restart" }) {
		t.Errorf("audit %+v", audit)
	}
	if _, body := b.get(automationsPath); !strings.Contains(body, "Suites d&#39;étapes") && !strings.Contains(body, "Suites d'étapes") || !strings.Contains(body, "alice-smp") {
		t.Error("the steps are not shown")
	}
}

// Without approval: an administrator only, after a trial of these very steps.
func TestStepsWithoutApproval(t *testing.T) {
	s, st, f, h, _ := withSteps(t)
	b, ops := &browser{t: t, h: h}, &browser{t: t, h: h}
	b.login("keny", testPassword)
	ops.login("ops", testPassword)
	auto := url.Values{"then_0_auto": {"1"}}
	if res, body := ops.post(stepsForm, stepsPost, stepsInput(auto)); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Seul un administrateur") {
		t.Errorf("by a technician: %d", res.StatusCode)
	}
	res, body := b.post(stepsForm, stepsPost, stepsInput(auto))
	m := triedRe.FindStringSubmatch(body)
	if rules, _ := st.AutomationRules(t.Context()); res.StatusCode != http.StatusOK || len(rules) != 2 || m == nil || !strings.Contains(body, "Pas encore enregistrée") || !strings.Contains(body, "Le panel répond") || len(f.calls) != 0 {
		t.Fatalf("saved without a trial: %d, %d rules, %v", res.StatusCode, len(rules), f.calls)
	}
	// Another step after the trial: another trial.
	if res, _ := b.post(stepsForm, stepsPost, stepsInput(url.Values{"then_0_auto": {"1"}, "tried": {m[1]}, "per_day": {"9"}})); res.StatusCode != http.StatusOK {
		t.Errorf("an old trial counts: %d", res.StatusCode)
	}
	auto.Set("tried", m[1])
	if res, _ := b.post(stepsForm, stepsPost, stepsInput(auto)); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("after the trial: %d", res.StatusCode)
	}
	s.Automations.Pass(t.Context())
	eventually(t, "restarted", func() bool {
		s.Automations.Pass(t.Context())
		return flowsOf(t, st)[0].State == automate.FlowDone
	})
	if len(f.calls) != 1 {
		t.Errorf("calls %v", f.calls)
	}
	audit, _ := st.ListAudit(t.Context(), store.AuditFilter{Target: stepServer})
	if !slices.ContainsFunc(audit, func(e store.AuditEvent) bool {
		return strings.HasPrefix(e.Actor, "automation:") && e.Action == "restart" && e.Step == store.StepDone
	}) {
		t.Errorf("audit %+v", audit)
	}
	// Who may not act alone may pause it, not start it again nor copy it.
	x := lastRule(t, st)
	one := automationsPath + "/regles/" + x.ID
	ops.post(automationsPath, one+"/mode", url.Values{"version": {"1"}})
	ops.post(automationsPath, one+"/mode", url.Values{"version": {"2"}, "on": {"1"}})
	if lastRule(t, st).Mode != automate.Off {
		t.Error("a technician turned it on again")
	}
	b.post(automationsPath, one+"/mode", url.Values{"version": {"2"}, "on": {"1"}})
	if lastRule(t, st).Mode != automate.On {
		t.Error("the administrator could not")
	}
}

// What was allowed is read again when the act leaves the queue.
func TestStepAllowedNoMore(t *testing.T) {
	s, st, f, _, _ := withSteps(t)
	r := automate.Rule{ID: "z", Name: "Z", Trigger: "server_memory", Threshold: 95, Mode: automate.Off, Then: []automate.Step{{Do: automate.DoRestart, Auto: true}}}
	if err := r.Check(); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveAutomationRule(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	a := s.RuleActions()
	if err := a.Do(t.Context(), automate.Order{ID: "o1", Rule: "z", Do: automate.DoRestart, Target: stepServer, Auto: true}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "closed", func() bool { o, _ := a.Outcome(t.Context(), "o1"); return o == automate.StepFailed })
	if err := a.Do(t.Context(), automate.Order{ID: "o2", Rule: "z", Do: automate.DoSuspend, Target: "clientxcms:main:101", Auto: true}); err == nil {
		t.Error("a suspension without approval")
	}
	if len(f.calls) != 0 {
		t.Errorf("calls %v", f.calls)
	}
	if o, _ := a.Outcome(t.Context(), "never"); o != automate.StepUnknown {
		t.Errorf("unknown order: %s", o)
	}
}

// A step starts a long work of an extension, with what the team wrote.
func TestStepStartsAWork(t *testing.T) {
	s, st, _, h, _ := withSteps(t)
	e, _ := st.ExtensionByID(t.Context(), "org.a.x")
	e.Granted = []string{extension.PermJobs, extension.PermInfra}
	if _, err := st.SaveExtension(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	in := stepsInput(url.Values{"then_count": {"1"}, "then_0_do": {"job.run"}, "then_0_target": {"org.a.x/report"}, "then_0_args": {`{"all":"{objet}"}`}, "then_0_wait": {"1"}})
	if res, body := b.post(stepsForm, stepsPost, in); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	s.Automations.Pass(t.Context())
	id := flowsOf(t, st)[0].Steps[0].Order
	if _, body := b.get(proposalsPath); !strings.Contains(body, id+"/approuver") {
		t.Error("cannot be approved")
	}
	b.post(proposalsPath, proposalsPath+"/"+id+"/approuver", url.Values{})
	list, _ := st.Jobs(t.Context(), 10)
	if len(list) != 1 || list[0].Extension != "org.a.x" || list[0].Args != `{"all":"`+stepServer+`"}` || strings.HasSuffix(list[0].Subject, "/") || list[0].By != "keny" {
		t.Errorf("jobs %+v", list)
	}
	if _, body := b.get(jobsPath); !strings.Contains(body, "keny") {
		t.Error("who approved it is not shown")
	}
	if err := (ruleActions{s}).Do(t.Context(), automate.Order{ID: "second", Rule: "r", Do: automate.DoJob, Target: "org.a.x/report", Args: `{"all":"other"}`, Auto: true}); err != nil {
		t.Fatal(err)
	}
	if more, _ := st.Jobs(t.Context(), 10); len(more) != 2 {
		t.Errorf("a work with other settings was taken for the first one: %+v", more)
	}
	if p, _ := st.ProposalByID(t.Context(), id); p.Work != list[0].ID {
		t.Errorf("the job of the request is not known: %+v", p)
	}
}

// A step may wait for the end of the work, and stop there if it failed.
func TestStepWaitsForTheWork(t *testing.T) {
	// Without the runner of withSteps, which settles the jobs it finds as it starts.
	s, st, _, _ := liveServer(t)
	asking(t, s, st)
	s.Jobs = &jobs.Runner{Store: st, Keys: &turn.Keys{}, Now: s.Now, Logf: t.Logf}
	a := ruleActions{s}
	now := s.Now().UTC()
	for state, want := range map[string]string{store.JobQueued: automate.StepRunning, store.JobRunning: automate.StepRunning, store.JobDone: automate.StepDone, store.JobFailed: automate.StepFailed,
		store.JobCanceled: automate.StepFailed, store.JobInterrupted: automate.StepUnknown, "": automate.StepUnknown} {
		id := "w" + state
		p := store.Proposal{ID: id, Rule: "r", Action: store.ProposeJob, Target: "org.a.x/report", State: store.ProposalDone, CreatedAt: now, ExpiresAt: now.Add(time.Hour), Wait: true}
		if err := st.AddProposal(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		if state != "" {
			if err := errors.Join(st.AddJob(t.Context(), store.Job{ID: "j" + state, Kind: "none", State: state, CreatedAt: now, QueuedAt: now}), st.NoteProposalWork(t.Context(), id, "j"+state)); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := a.Outcome(t.Context(), id); err != nil || got != want {
			t.Errorf("%q: %q, %v, want %q", state, got, err, want)
		}
	}
}

// What an automation asks for can be refused from the list.
func TestStepRefused(t *testing.T) {
	s, st, _, h, _ := withSteps(t)
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	b.post(stepsForm, stepsPost, stepsInput(nil))
	s.Automations.Pass(t.Context())
	id := flowsOf(t, st)[0].Steps[0].Order
	if res, _ := b.post(proposalsPath, proposalsPath+"/"+id+"/refuser", url.Values{}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("%d", res.StatusCode)
	}
	s.Automations.Pass(t.Context())
	if x := flowsOf(t, st)[0]; x.State != automate.FlowStopped || x.Steps[0].State != automate.StepRefused {
		t.Errorf("%+v", x)
	}
}

func TestFlowStop(t *testing.T) {
	s, st, _, h, _ := withSteps(t)
	b, compta := &browser{t: t, h: h}, &browser{t: t, h: h}
	b.login("keny", testPassword)
	compta.login("compta", testPassword)
	b.post(stepsForm, stepsPost, stepsInput(nil))
	s.Automations.Pass(t.Context())
	fl := flowsOf(t, st)[0]
	stop := automationsPath + "/suites/" + fl.ID + "/arreter"
	if res, _ := compta.post("/", stop, url.Values{}); res.StatusCode == http.StatusSeeOther {
		t.Errorf("by billing: %d", res.StatusCode)
	}
	b.post(automationsPath, stop, url.Values{})
	if x := flowsOf(t, st)[0]; x.State != automate.FlowStopped {
		t.Errorf("%+v", x)
	}
	if p, _ := st.ProposalByID(t.Context(), fl.Steps[0].Order); p.State != store.ProposalRefused {
		t.Errorf("the request stays: %s", p.State)
	}
	for _, p := range []string{automationsPath, automationHistoryPath} {
		if _, body := b.get(p); !strings.Contains(body, "arrêtée par keny") {
			t.Errorf("%s does not tell", p)
		}
	}
	if res, _ := b.post(automationsPath, automationsPath+"/suites/nope/arreter", url.Values{}); res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown: %d", res.StatusCode)
	}
}

func TestStepsInEnglish(t *testing.T) {
	s, _, _, h, _ := withSteps(t)
	s.Lang = "en"
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	check := func(path, body string) {
		t.Helper()
		// What a person typed, and what was sent to the team, stay as written.
		body = strings.NewReplacer("« ok »", "", "« zzz »", "").Replace(body)
		for _, line := range strings.Split(tagRe.ReplaceAllString(body, "\n"), "\n") {
			if line = strings.TrimSpace(line); line != "" && isFrench(line) && !strings.Contains(line, "alice-smp") && !strings.HasPrefix(line, "• ") && !strings.HasPrefix(line, "Accord demandé") && !strings.Contains(line, "Client suspendu") && !strings.Contains(line, "plein") {
				t.Errorf("%s: French left: %q", path, line)
			}
		}
	}
	in := stepsInput(url.Values{"then_count": {"5"}, "then_2_do": {"wait"}, "then_2_minutes": {"5"}, "then_3_do": {"check"}, "then_4_do": {"service.suspend"}, "then_4_target": {"clientxcms:main:101"}, "then_0_auto": {"1"},
		"then_1_text": {"ok"}, "cond": {"name_has"}, "cond_value": {"zzz"}, "else_count": {"1"}, "else_0_do": {"server.restart"}, "name": {"Full"}, "note": {""}})
	_, body := b.post(stepsForm, stepsPost, in) // shows its trial
	check("trial", body)
	in["then_0_auto"] = nil
	if res, _ := b.post(stepsForm, stepsPost, in); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("%d", res.StatusCode)
	}
	s.Automations.Pass(t.Context())
	for _, p := range []string{automationsPath, automationHistoryPath, proposalsPath, automationsPath + "/nouvelle?modele=nuit"} {
		_, body := b.get(p)
		if p == proposalsPath {
			body = strings.ReplaceAll(body, "Automatisation «", "")
		}
		check(p, body)
	}
	for _, e := range []error{automate.ErrStep, automate.ErrSteps, automate.ErrStepText, automate.ErrStepWait, automate.ErrStepTarget, automate.ErrStepAuto, automate.ErrStepArgs, automate.ErrElse, automate.ErrLimits, automate.ErrCondHours} {
		if isFrench(catalogs["en"].text(e.Error())) {
			t.Errorf("no English for %q", e)
		}
	}
}

// A backup is approved from the list or allowed in advance, never deletes
// another, and what cut it is not taken for one under way.
func TestStepBacksUp(t *testing.T) {
	s, st, p, _, _, _ := moveServer(t)
	asking(t, s, st)
	withAutomations(t, s, st)
	s.Automations.Metrics = automate.UsageMetrics
	s.Automations.Samples = func(context.Context) ([]automate.Sample, error) {
		return []automate.Sample{{Ref: stepServer, Name: "alice-smp", Metric: "server_memory_percent", Value: 99, At: s.Now(), Server: true}}, nil
	}
	s.Running = &extension.Supervisor{Store: st, Now: s.Now, Logf: t.Logf}
	s.Automations.Actions = s.RuleActions()
	s.RegisterJobs()
	h, err := s.Handler()
	if err != nil {
		t.Fatal(err)
	}
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	in := stepsInput(url.Values{"then_count": {"1"}, "then_0_do": {"server.backup"}})
	if res, body := b.post(stepsForm, stepsPost, in); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	s.Automations.Pass(t.Context())
	id := flowsOf(t, st)[0].Steps[0].Order
	if _, body := b.get(proposalsPath); !strings.Contains(body, id+"/approuver") {
		t.Fatal("cannot be approved")
	}
	b.post(proposalsPath, proposalsPath+"/"+id+"/approuver", url.Values{})
	b.post(proposalsPath, proposalsPath+"/"+id+"/approuver", url.Values{}) // not twice
	a := s.RuleActions()
	eventually(t, "backed up", func() bool { o, _ := a.Outcome(t.Context(), id); return o == automate.StepDone })
	if x, _ := st.ProposalByID(t.Context(), id); x.Backup == "" || x.DecidedBy != "keny" || len(p.snaps) != 1 {
		t.Errorf("%+v, %d backups", x, len(p.snaps))
	}
	s.Automations.Pass(t.Context())
	if x := flowsOf(t, st)[0]; x.State != automate.FlowDone {
		t.Errorf("%+v", x)
	}

	// In advance: the trial says there is no room, and nothing is deleted.
	p.full = true
	in.Set("then_0_auto", "1")
	if _, body := b.post(stepsForm, stepsPost, in); !strings.Contains(body, "déjà toutes les sauvegardes") {
		t.Errorf("trial: %s", body)
	}
	r := automate.Rule{ID: "z", Name: "Z", Trigger: "server_memory", Threshold: 95, Mode: automate.On, Then: []automate.Step{{Do: automate.DoBackup, Auto: true}}}
	if err := r.Check(); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveAutomationRule(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	order := func(id, want string) {
		t.Helper()
		if err := a.Do(t.Context(), automate.Order{ID: id, Rule: "z", RuleName: "Z", Do: automate.DoBackup, Target: stepServer, Auto: true}); err != nil {
			t.Fatal(err)
		}
		eventually(t, id+" "+want, func() bool { o, _ := a.Outcome(t.Context(), id); return o == want })
	}
	order("full", automate.StepFailed)
	p.full = false
	order("room", automate.StepDone)
	if len(p.snaps) != 2 {
		t.Errorf("%d backups", len(p.snaps))
	}
	if err := a.Drop(t.Context(), "room", "keny"); err != nil {
		t.Error(err)
	}
	if o, _ := a.Outcome(t.Context(), "room"); o != automate.StepDone {
		t.Errorf("dropped once done: %s", o)
	}

	// Cairn stopped in the middle: no operation is left for it.
	old := s.Now().Add(-2 * time.Minute)
	for id, at := range map[string]time.Time{"cut": old, "fresh": s.Now()} {
		if err := st.AddProposal(t.Context(), store.Proposal{ID: id, Rule: "z", Action: store.ProposeBackup, Target: stepServer, State: store.ProposalRunning, Auto: true, CreatedAt: at, ExpiresAt: at.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	if o, _ := a.Outcome(t.Context(), "cut"); o != automate.StepUnknown {
		t.Errorf("cut: %s", o)
	}
	if o, _ := a.Outcome(t.Context(), "fresh"); o != automate.StepRunning {
		t.Errorf("fresh: %s", o)
	}
}
