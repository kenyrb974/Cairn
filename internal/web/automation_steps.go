package web

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/action"
	"github.com/kenyrb974/cairn/internal/automate"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/store"
)

// The steps of the automations: how they are written in the form, and how
// they act. An act is a proposal, like those of the extensions: a person
// approves it on the ordinary page of the action, with their own rights, or
// an administrator allowed it in advance and it goes through the queue.

const (
	jobRule       = "automation.action"
	jobRuleBackup = "automation.backup" // for hours: it keeps no restart waiting
	ruleAskLife   = 7 * 24 * time.Hour
	stepCheckTime = 20 * time.Second
)

func ruleActor(id string) string { return "automation:" + id }

// RuleActions lets the automations act through this console. Set it before
// RegisterJobs.
func (s *Server) RuleActions() automate.Actions {
	if _, ok := s.proposalStore(); !ok || s.Jobs == nil {
		return nil
	}
	return ruleActions{s}
}

type ruleActions struct{ s *Server }

func (a ruleActions) Do(ctx context.Context, o automate.Order) error {
	s := a.s
	st, _ := s.proposalStore()
	now := s.Now().UTC().Truncate(time.Millisecond)
	p := store.Proposal{ID: o.ID, Rule: o.Rule, RuleName: o.RuleName, Needs: o.Needs, Action: o.Do, Target: o.Target, Reason: truncate(o.Reason, 500), Title: o.Name, Args: o.Args, Wait: o.Wait,
		State: store.ProposalOpen, CreatedAt: now, ExpiresAt: now.Add(ruleAskLife), Auto: o.Auto}
	if o.Args != "" { // with other settings it is another work: not the one already waiting
		sum := sha256.Sum256([]byte(o.Args))
		p.Key = hex.EncodeToString(sum[:12])
	}
	detail := o.Do + " : " + truncate(o.Reason, 200)
	if o.Auto {
		p.State, detail = store.ProposalRunning, "sans approbation, "+detail
	}
	if err := st.AddProposal(ctx, p); err != nil {
		return err
	}
	s.auditEvent(ctx, ruleActor(o.Rule), "proposal.add", p.Target, store.StepDone, detail)
	if !o.Auto {
		return nil
	}
	var err error
	switch {
	case o.Do == store.ProposeRestart, o.Do == store.ProposeBackup:
		err = s.queueRuleAction(ctx, p, ruleActor(o.Rule))
	case o.Do == store.ProposeJob && s.Running != nil:
		if err = s.Running.StartProposed(ctx, p, ruleActor(o.Rule)); err == nil {
			a.decide(ctx, p.ID, store.ProposalDone, "")
		}
	default:
		err = errors.New("action non permise sans approbation")
	}
	if err != nil {
		a.decide(ctx, p.ID, store.ProposalFailed, "")
	}
	return err
}

func (s *Server) queueRuleAction(ctx context.Context, p store.Proposal, by string) error {
	kind := jobRule
	if p.Action == store.ProposeBackup {
		kind = jobRuleBackup
	}
	_, _, err := s.Jobs.Put(ctx, store.Job{Kind: kind, Subject: p.ID, By: by, Title: p.Title})
	return err
}

// startRuleBackup puts in the queue a backup that a person approved.
func (s *Server) startRuleBackup(ctx context.Context, p store.Proposal, by string) error {
	st, _ := s.proposalStore()
	if err := st.DecideProposal(ctx, p.ID, store.ProposalRunning, by, s.Now().UTC().Truncate(time.Millisecond)); err != nil {
		return err
	}
	err := s.queueRuleAction(ctx, p, by)
	if err != nil {
		ruleActions{s}.decide(ctx, p.ID, store.ProposalFailed, by)
	}
	return err
}

func (a ruleActions) JobName(ctx context.Context, target string) string {
	works, err := a.s.extensionWorks(ctx)
	if err != nil {
		a.s.Logf("automatisations : travaux des extensions non lus : %v", err)
	}
	if i := slices.IndexFunc(works, func(w workOption) bool { return w.ID == target }); i >= 0 {
		return works[i].Label
	}
	return ""
}

func (a ruleActions) decide(ctx context.Context, id, state, by string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	st, _ := a.s.proposalStore()
	if err := st.DecideProposal(ctx, id, state, by, a.s.Now().UTC()); err != nil {
		a.s.Logf("automatisations : demande %s : %v", id, err)
	}
}

func (a ruleActions) Outcome(ctx context.Context, id string) (string, error) {
	st, _ := a.s.proposalStore()
	p, err := st.ProposalByID(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return automate.StepUnknown, nil
	}
	if err != nil {
		return "", err
	}
	if cut, err := a.cut(ctx, p); err != nil {
		return "", err
	} else if cut {
		a.decide(ctx, id, store.ProposalUnknown, p.DecidedBy)
		return automate.StepUnknown, nil
	}
	switch state := p.Now(a.s.Now()); {
	case state == store.ProposalOpen:
		return automate.StepAsked, nil
	case state == store.ProposalRunning:
		return automate.StepRunning, nil
	case state == store.ProposalDone && p.Wait:
		return a.workOutcome(ctx, p.Work)
	case state == store.ProposalDone:
		return automate.StepDone, nil
	case state == store.ProposalFailed && p.State == store.ProposalFailed:
		return automate.StepFailed, nil
	case state == store.ProposalRefused, state == store.ProposalExpired:
		return automate.StepRefused, nil
	}
	return automate.StepUnknown, nil // cut while it ran
}

// workOutcome is the end of a job of an extension, for a step that waits.
func (a ruleActions) workOutcome(ctx context.Context, id string) (string, error) {
	j, err := a.s.Jobs.Store.JobByID(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return automate.StepUnknown, nil
	case err != nil:
		return "", err
	case j.Open():
		return automate.StepRunning, nil
	case j.State == store.JobDone:
		return automate.StepDone, nil
	case j.State == store.JobInterrupted:
		return automate.StepUnknown, nil
	}
	return automate.StepFailed, nil
}

// cut reports an act whose operation ended without saying how: Cairn stopped,
// or someone cancelled it. A backup would else seem under way for hours.
func (a ruleActions) cut(ctx context.Context, p store.Proposal) (bool, error) {
	since := p.CreatedAt
	if p.DecidedAt != nil {
		since = *p.DecidedAt
	}
	if p.State != store.ProposalRunning || p.Action == store.ProposeJob || a.s.Now().Sub(since) < time.Minute { // it may be on its way to the queue
		return false, nil
	}
	open, err := a.s.Jobs.Store.OpenJobs(ctx)
	if err != nil || slices.ContainsFunc(open, func(j store.Job) bool { return j.Subject == p.ID }) {
		return false, err
	}
	p, err = a.s.Extensions.Store.ProposalByID(ctx, p.ID) // it may have ended meanwhile
	return err == nil && p.State == store.ProposalRunning, err
}

func (a ruleActions) Drop(ctx context.Context, id, by string) error {
	st, _ := a.s.proposalStore()
	if p, err := st.ProposalByID(ctx, id); err == nil && p.State != store.ProposalOpen {
		return nil // under way: it is not undone
	}
	err := st.DecideProposal(ctx, id, store.ProposalRefused, by, a.s.Now().UTC())
	if errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrNotFound) {
		return nil // answered meanwhile
	}
	return err
}

func (s *Server) registerRuleActions() {
	s.Jobs.Register(jobs.Kind{Name: jobRuleBackup, Label: "Action d'une automatisation", Perm: store.PermInfra, Pool: jobRuleBackup, Plan: func(_ context.Context, j store.Job) ([]jobs.Step, error) {
		return []jobs.Step{{Key: "action", Label: "Sauvegarder le serveur", About: j.Title, Alone: true, Timeout: store.BackupLimit, Run: func(ctx context.Context, pr *jobs.Progress) error {
			return s.runRuleAction(ctx, j.Subject, pr.Note)
		}}}, nil
	}})
	s.Jobs.Register(jobs.Kind{Name: jobRule, Label: "Action d'une automatisation", Perm: store.PermInfra, Pool: jobRule, Plan: func(_ context.Context, j store.Job) ([]jobs.Step, error) {
		return []jobs.Step{{Key: "action", Label: "Redémarrer le serveur", About: j.Title, Run: func(ctx context.Context, pr *jobs.Progress) error {
			return s.runRuleAction(ctx, j.Subject, pr.Note)
		}}}, nil
	}})
}

// runRuleAction does an act allowed in advance, or a backup a person approved.
// What was allowed is read again: the act may have waited behind others. The
// queue holds actionLock, but not for a backup, which reserves its server.
func (s *Server) runRuleAction(ctx context.Context, id string, note func(string)) error {
	st, ok := s.proposalStore()
	if !ok || s.Automations == nil {
		return errors.New("automatisations indisponibles")
	}
	p, err := st.ProposalByID(ctx, id)
	if err != nil {
		return err
	}
	if p.Now(s.Now()) != store.ProposalRunning || p.Rule == "" || p.Action != store.ProposeRestart && p.Action != store.ProposeBackup {
		return errors.New("cette demande est déjà close")
	}
	a := ruleActions{s}
	if p.Auto {
		rules, err := s.Automations.Store.AutomationRules(ctx)
		if err == nil && !slices.ContainsFunc(rules, func(r automate.Rule) bool {
			return r.ID == p.Rule && r.Mode == automate.On && r.Auto() && !r.UpdatedAt.After(p.CreatedAt)
		}) {
			err = errors.New("l'automatisation a été modifiée, mise en pause ou retirée")
		}
		if err != nil {
			a.decide(ctx, id, store.ProposalFailed, "")
			return err
		}
	} else if p.DecidedBy == "" {
		return errors.New("personne n'a approuvé cette demande")
	}
	if p.Action == store.ProposeBackup {
		out, err := s.backupFor(ctx, p)
		if out.State == "" {
			out.State = store.ProposalFailed
		}
		if out.Backup != "" {
			c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			if err := st.NoteProposal(c, id, out.Backup, ""); err != nil {
				s.Logf("automatisations : demande %s : %v", id, err)
			}
			cancel()
		}
		a.decide(ctx, id, out.State, p.DecidedBy)
		s.Automations.Wake()
		if err == nil {
			note(out.Note)
		}
		return err
	}
	_, err = s.restartNow(ctx, p.Target, ruleActor(p.Rule), func(string) bool { return true })
	state := restartOutcome(err)
	a.decide(ctx, id, state, "")
	s.Automations.Wake()
	switch state {
	case store.ProposalFailed:
		return errors.New(restartErrorFR(err))
	case store.ProposalUnknown:
		note(restartErrorFR(err))
	default:
		note("Redémarrage vérifié : le serveur est reparti.")
	}
	return nil
}

// --- form ------------------------------------------------------------------------

type stepRow struct {
	automate.Step
	N      int
	Prefix string // of the names of its fields
	Label  string
	Name   string // of what it acts on
	Gone   bool
	Acts   bool
	State  string // of a flow
	At     *time.Time
	Check  string // trial: what the panel said
	Bad    bool

	// Form only.
	Own     string // label of "the one concerned", "" when there is none
	Targets []option
	MayAuto bool
	Last    bool
}

type branchForm struct {
	Name  string // then, else
	Steps []stepRow
	Kinds []automate.StepKind // to add one
}

type planRow struct {
	For   string
	Else  bool
	Steps []stepRow
}

// workOption is a long work of an extension that a step may start.
type workOption struct {
	ID, Label string
	Needs     []string
}

func (s *Server) extensionWorks(ctx context.Context) ([]workOption, error) {
	st, ok := s.proposalStore()
	if !ok || s.Running == nil {
		return nil, nil
	}
	list, err := st.Extensions(ctx)
	if err != nil {
		return nil, err
	}
	var out []workOption
	for _, e := range list {
		m, err := extension.ManifestOf(e, e.Version)
		if err != nil || !extension.MayWork(e) {
			continue
		}
		for _, j := range m.Jobs {
			out = append(out, workOption{e.ID + "/" + j.Name, m.Name + " : " + j.Label, extension.ConsolePerms(e.Granted)})
		}
	}
	return out, nil
}

func (s *Server) stepRows(steps []automate.Step, ref string, inv *core.Inventory, works []workOption) []stepRow {
	var out []stepRow
	for i, x := range steps {
		k, _ := automate.StepKindByID(x.Do)
		row := stepRow{Step: x, N: i + 1, Label: k.Label, Acts: x.Acts()}
		if row.Acts {
			t := x
			t.Target = cmp.Or(x.Target, ref)
			if x.Do == automate.DoJob {
				if j := slices.IndexFunc(works, func(w workOption) bool { return w.ID == x.Target }); j >= 0 {
					row.Name = works[j].Label
				} else {
					row.Name, row.Gone = x.Target, true
				}
			} else if t.Target != "" {
				var ok bool
				if row.Name, ok = automate.TargetName(inv, t); !ok {
					row.Name, row.Gone = t.Target, true
				}
			}
		}
		out = append(out, row)
	}
	return out
}

// branches prepares the two lists of steps of the form.
func (s *Server) branches(r *http.Request, x automate.Rule, t automate.Trigger) ([]branchForm, error) {
	inv, _, err := s.loadInventory(r.Context())
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	works, err := s.extensionWorks(r.Context())
	if err != nil {
		return nil, err
	}
	v := viewerOf(r)
	var servers, services, jobs []option
	if inv != nil && v.CanRead(store.PermInfra) {
		for _, a := range inv.Servers {
			servers = append(servers, option{Value: a.Ref.String(), Label: cmp.Or(a.Name, a.Ref.String())})
		}
	}
	if inv != nil && v.CanRead(store.PermCustomers) {
		for _, a := range inv.Services {
			services = append(services, option{Value: a.Ref.String(), Label: cmp.Or(a.Name, a.Ref.String()) + " (" + cmp.Or(a.Product, a.Ref.ID) + ")"})
		}
	}
	for _, w := range works {
		jobs = append(jobs, option{Value: w.ID, Label: w.Label})
	}
	byLabel := func(a, b option) int {
		return cmp.Or(strings.Compare(a.Label, b.Label), strings.Compare(a.Value, b.Value))
	}
	slices.SortFunc(servers, byLabel)
	slices.SortFunc(services, byLabel)
	var kinds []automate.StepKind
	for _, k := range automate.StepKinds {
		acts := automate.Step{Do: k.ID}.Acts()
		if k.ID == automate.DoCheck && t.Event || acts && s.Automations.Actions == nil || k.ID == automate.DoJob && len(jobs) == 0 {
			continue
		}
		kinds = append(kinds, k)
	}
	var out []branchForm
	for _, b := range []struct {
		name  string
		steps []automate.Step
	}{{"then", x.Then}, {"else", x.Else}} {
		f := branchForm{Name: b.name, Kinds: kinds, Steps: s.stepRows(b.steps, "", inv, works)}
		if len(b.steps) >= automate.MaxSteps {
			f.Kinds = nil
		}
		for i := range f.Steps {
			row := &f.Steps[i]
			k, _ := automate.StepKindByID(row.Do)
			row.Prefix, row.MayAuto, row.Last = b.name+"_"+strconv.Itoa(i)+"_", k.Auto, i == len(f.Steps)-1
			var from []option
			switch row.Do {
			case automate.DoRestart, automate.DoBackup:
				from = servers
				if t.Gives() == "server" {
					row.Own = "Le serveur concerné"
				}
			case automate.DoSuspend, automate.DoUnsuspend:
				from = services
				if t.Gives() == "service" {
					row.Own = "Le service concerné"
				}
			case automate.DoJob:
				from = jobs
			default:
				continue
			}
			row.Targets = slices.Clone(from)
			found := row.Target == ""
			for j := range row.Targets {
				if row.Targets[j].Value == row.Target {
					row.Targets[j].Selected, found = true, true
				}
			}
			if !found {
				row.Targets = append(row.Targets, option{Value: row.Target, Label: row.Target, Selected: true})
			}
		}
		out = append(out, f)
	}
	return out, nil
}

// postedSteps reads a branch. changed: a button asked for another list of
// steps, and nothing else.
func postedSteps(r *http.Request, name string) (steps []automate.Step, changed bool) {
	count, _ := strconv.Atoi(r.PostFormValue(name + "_count"))
	for i := range min(max(count, 0), automate.MaxSteps) {
		v := func(k string) string {
			return strings.TrimSpace(r.PostFormValue(name + "_" + strconv.Itoa(i) + "_" + k))
		}
		minutes, _ := strconv.Atoi(v("minutes")) // zero is refused later
		steps = append(steps, automate.Step{Do: v("do"), Target: v("target"), Minutes: minutes, Text: v("text"), Args: v("args"), Wait: v("wait") != "", Auto: v("auto") != ""})
	}
	act, n, _ := strings.Cut(r.PostFormValue("steps"), " ")
	i, err := strconv.Atoi(n)
	switch {
	case act == name+"_add":
		if k, ok := automate.StepKindByID(r.PostFormValue(name + "_new")); ok && len(steps) < automate.MaxSteps {
			steps = append(steps, automate.Step{Do: k.ID, Wait: k.ID == automate.DoJob, Minutes: map[bool]int{true: 10}[k.ID == automate.DoWait]})
		}
	case err != nil || i < 0 || i >= len(steps):
		return steps, false
	case act == name+"_drop":
		steps = slices.Delete(steps, i, i+1)
	case act == name+"_up" && i > 0:
		steps[i-1], steps[i] = steps[i], steps[i-1]
	default:
		return steps, false
	}
	return steps, true
}

// refuseSteps says why this account cannot turn the steps of a rule on: who
// could not do an action does not have it done by Cairn, and only an
// administrator does without the approval of a person.
func (s *Server) refuseSteps(r *http.Request, x automate.Rule) (string, error) {
	if !x.Acts() {
		return "", nil
	}
	if s.Automations.Actions == nil {
		return "Cette console ne peut pas agir : retire les étapes qui agissent.", nil
	}
	v := viewerOf(r)
	works, err := s.extensionWorks(r.Context())
	if err != nil {
		return "", err
	}
	inv, _, err := s.loadInventory(r.Context())
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	for _, st := range slices.Concat(x.Then, x.Else) {
		if !st.Acts() {
			continue
		}
		k, _ := automate.StepKindByID(st.Do)
		may := v.CanWrite(k.Perm)
		if st.Do == automate.DoJob {
			i := slices.IndexFunc(works, func(w workOption) bool { return w.ID == st.Target })
			if i < 0 {
				return "Ce travail d'extension n'existe plus : choisis-en un autre.", nil
			}
			may = maySend(v, extension.Screen{Needs: works[i].Needs})
		} else if st.Target != "" {
			if _, ok := automate.TargetName(inv, st); !ok {
				return "Un serveur ou un service choisi dans les étapes n'existe plus.", nil
			}
		}
		if !may {
			return "Ton rôle ne permet pas une des actions choisies : tu ne peux pas la confier à Cairn.", nil
		}
		if st.Auto && !v.CanWrite(store.PermSettings) {
			return "Seul un administrateur peut laisser Cairn agir sans demander.", nil
		}
	}
	return "", nil
}

// stepsMark changes when what a rule would do changes: a trial of other
// steps does not count.
func stepsMark(x automate.Rule) string {
	x.ID, x.Name, x.Mode, x.Version, x.UpdatedAt, x.UpdatedBy, x.Tried = "", "", "", 0, time.Time{}, "", false
	raw, _ := json.Marshal(x)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:12])
}

// planRows shows the steps of a trial. The servers to restart or to back up
// are read on their panel, which changes nothing.
func (s *Server) planRows(ctx context.Context, plans []automate.PreviewPlan) []planRow {
	inv, _, _ := s.loadInventory(ctx)
	works, _ := s.extensionWorks(ctx)
	ctx, cancel := context.WithTimeout(ctx, stepCheckTime)
	defer cancel()
	seen := map[string]string{}
	var out []planRow
	for _, p := range plans {
		row := planRow{For: p.For, Else: p.Else, Steps: s.stepRows(p.Steps, p.Ref, inv, works)}
		for i := range row.Steps {
			x := &row.Steps[i]
			if x.Do != automate.DoRestart && x.Do != automate.DoBackup || x.Gone {
				continue
			}
			ref := cmp.Or(x.Target, p.Ref)
			check, known := seen[x.Do+ref]
			if !known {
				if x.Do == automate.DoBackup {
					check = s.checkBackup(ctx, inv, ref)
				} else if _, err := s.planRestart(ctx, ref); err != nil {
					check = restartErrorFR(err)
				}
				seen[x.Do+ref] = check
			}
			if x.Check, x.Bad = check, check != ""; !x.Bad {
				x.Check = "Le panel répond et accepte ce serveur."
			}
		}
		out = append(out, row)
	}
	return out
}

// checkBackup says why a server could not be backed up now, "" when it could.
func (s *Server) checkBackup(ctx context.Context, inv *core.Inventory, ref string) string {
	place, err := s.vault(ctx, inv, ref)
	if err == nil {
		var st core.PlaceState
		if st, err = place.State(ctx); err == nil && st.Busy {
			err = action.ErrBusyServer
		} else if err == nil && st.Snapshots <= 0 {
			err = action.ErrFull
		}
	}
	if err != nil {
		return backupErrorFR(err)
	}
	return ""
}

// --- what they did -----------------------------------------------------------------

type flowRow struct {
	automate.Flow
	Steps       []stepRow
	Label, Tone string
	MayStop     bool
}

var flowLabels = map[string][2]string{
	automate.FlowRunning: {"En cours", "info"},
	automate.FlowDone:    {"Terminée", "ok"},
	automate.FlowStopped: {"Arrêtée", "warn"},
	automate.FlowFailed:  {"Échec", "bad"},
}

func maySeeFlow(v *viewer, f automate.Flow) bool {
	return maySee(v, f.Trigger) && !slices.ContainsFunc(f.Needs, func(p string) bool { return !v.CanRead(p) })
}

func (s *Server) flowRows(ctx context.Context, v *viewer, rule string, limit int) ([]flowRow, error) {
	list, err := s.Automations.Store.AutomationFlows(ctx, rule, "", time.Time{}, limit)
	if err != nil {
		return nil, err
	}
	works, err := s.extensionWorks(ctx)
	if err != nil {
		return nil, err
	}
	var out []flowRow
	for _, f := range list {
		if !maySeeFlow(v, f) {
			continue
		}
		l := flowLabels[f.State]
		row := flowRow{Flow: f, Label: l[0], Tone: l[1], MayStop: f.State == automate.FlowRunning && v.CanWrite(store.PermAutomations)}
		for i, x := range f.Steps {
			k, _ := automate.StepKindByID(x.Do)
			if j := slices.IndexFunc(works, func(w workOption) bool { return x.Do == automate.DoJob && w.ID == x.Target }); j >= 0 {
				x.Name = works[j].Label
			}
			row.Steps = append(row.Steps, stepRow{Step: x.Step, N: i + 1, Label: k.Label, Name: x.Name, Acts: x.Acts(), State: x.State, At: cmp.Or(x.End, x.At)})
		}
		out = append(out, row)
	}
	return out, nil
}

func (s *Server) flowStop(w http.ResponseWriter, r *http.Request) {
	st, ok := s.automationStore(w, r)
	if !ok {
		return
	}
	f, err := st.AutomationFlow(r.Context(), r.PathValue("id"))
	if err != nil || !maySeeFlow(viewerOf(r), f) {
		if err == nil {
			err = store.ErrNotFound
		}
		s.automationMissing(w, r, err)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	by := viewerOf(r).Name()
	err = s.audited(ctx, by, "automation.stop", "automation:"+f.Rule, truncate(f.RuleName+" : "+f.Line, 200), func() error { return s.Automations.StopFlow(ctx, f, by) })
	switch {
	case errors.Is(err, store.ErrConflict):
		s.notify(r, &flash{Tone: "warn", Title: "Cette suite vient d'avancer ou de se terminer : regarde où elle en est."})
	case err != nil:
		s.fail(w, r, err)
		return
	default:
		s.notify(r, &flash{Tone: "ok", Title: "Suite arrêtée. Une action déjà lancée n'est pas annulée."})
	}
	http.Redirect(w, r, automationsPath, http.StatusSeeOther)
}
