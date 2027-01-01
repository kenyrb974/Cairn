package automate

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// A flow is the steps of a rule, done one after the other for one object.
// Its state is written before each act and read again at each pass, so that
// a stop of Cairn never does a thing twice: what was under way is then
// "unknown", and the flow ends there.
//
// This package decides when; it reaches no system itself. An act goes
// through Actions, which uses the ordinary ways of the console: proposals,
// reservations, audit log.

// What a step does.
const (
	DoMessage   = "message"
	DoWait      = "wait"
	DoCheck     = "check" // goes on only if the trigger is still true
	DoRestart   = store.ProposeRestart
	DoBackup    = store.ProposeBackup // never deletes an older one
	DoSuspend   = store.ProposeSuspend
	DoUnsuspend = store.ProposeUnsuspend
	DoJob       = store.ProposeJob // a long work of an extension
)

// Step is one step of a rule.
type Step struct {
	Do string `json:"do" bson:"do"`
	// Target is the server or the service; empty: the one the trigger is
	// about. For a job, "extension/name".
	Target  string `json:"target,omitempty" bson:"target,omitempty"`
	Minutes int    `json:"minutes,omitempty" bson:"minutes,omitempty"` // of a wait
	Text    string `json:"text,omitempty" bson:"text,omitempty"`       // of a message
	// Args are for a job, in JSON. ObjectArg in them is the reference of what
	// the trigger is about.
	Args string `json:"args,omitempty" bson:"args,omitempty"`
	// Wait, for a job: the step is over when the job is, not when it starts.
	Wait bool `json:"wait,omitempty" bson:"wait,omitempty"`
	// Auto: without the approval of a person, each time.
	Auto bool `json:"auto,omitempty" bson:"auto,omitempty"`
}

// ObjectArg, in the settings given to a job, is replaced by the reference of
// the server, service or machine concerned.
const ObjectArg = "{objet}"

// StepKind describes a step for the console.
type StepKind struct {
	ID, Label string
	Perm      string // to approve it; "" when it touches nothing, or depends on the extension
	Auto      bool   // may be allowed in advance
}

// StepKinds lists them all, in the order of the console.
var StepKinds = []StepKind{
	{ID: DoMessage, Label: "Écrire un message"},
	{ID: DoWait, Label: "Attendre"},
	{ID: DoCheck, Label: "Continuer seulement si le problème est toujours là"},
	{ID: DoRestart, Label: "Redémarrer le serveur", Perm: store.PermInfra, Auto: true},
	{ID: DoBackup, Label: "Sauvegarder le serveur", Perm: store.PermInfra, Auto: true},
	{ID: DoSuspend, Label: "Suspendre le service", Perm: store.PermCustomers},
	{ID: DoUnsuspend, Label: "Réactiver le service", Perm: store.PermCustomers},
	{ID: DoJob, Label: "Lancer un travail d'une extension", Auto: true},
}

// StepKindByID finds a kind.
func StepKindByID(id string) (StepKind, bool) {
	i := slices.IndexFunc(StepKinds, func(k StepKind) bool { return k.ID == id })
	if i < 0 {
		return StepKind{}, false
	}
	return StepKinds[i], true
}

// Acts reports whether the step changes something outside Cairn.
func (s Step) Acts() bool { return s.Do != DoMessage && s.Do != DoWait && s.Do != DoCheck }

// Acts reports whether a rule may change something, and Auto whether it may
// do so without a person.
func (r Rule) Acts() bool {
	return slices.ContainsFunc(r.steps(), Step.Acts)
}

func (r Rule) Auto() bool {
	return slices.ContainsFunc(r.steps(), func(s Step) bool { return s.Auto })
}

func (r Rule) steps() []Step { return slices.Concat(r.Then, r.Else) }

const (
	// MaxSteps bounds each branch.
	MaxSteps = 8

	minPause     = 5 // minutes between two acts on the same target, whatever the rules say
	DefaultPause = 60
	DefaultDay   = 3
	maxDay       = 20
	maxActsHour  = 10 // of one rule
	maxAtOnce    = 5  // objects: more is an outage, not a server to restart
	maxFailures  = 3  // in a day, before a person is asked again
	maxWait      = 1440
	maxLateStep  = time.Hour        // a step due for longer is not done any more
	maxBlind     = 30 * time.Minute // waiting for a new reading, in a check
)

const (
	ErrStep       = UserError("Une des étapes n'existe pas, ou ne va pas avec ce déclencheur.")
	ErrSteps      = UserError("Huit étapes au plus dans chaque suite.")
	ErrStepText   = UserError("Écris le message de l'étape (500 caractères au plus).")
	ErrStepWait   = UserError("Une étape « Attendre » demande une durée entre 1 et 1440 minutes.")
	ErrStepTarget = UserError("Choisis sur quoi l'étape agit : ce déclencheur ne désigne ni un serveur ni un service.")
	ErrStepAuto   = UserError("Suspendre ou réactiver un service demande toujours l'accord d'une personne.")
	ErrStepArgs   = UserError("Les réglages transmis à l'extension doivent être en JSON (2000 caractères au plus).")
	ErrElse       = UserError("Une suite « sinon » demande au moins une condition.")
	ErrLimits     = UserError("Limites invalides : une pause de 5 à 1440 minutes, et 1 à 20 actions par jour.")
)

// Gives is the sort of object a trigger is about, for the steps that act on
// "the one concerned": a server, a service, or nothing of the kind.
func (t Trigger) Gives() string {
	switch t.ID {
	case protocol.EventBackupFailed, protocol.EventServerCreated, "server_memory", "server_cpu", "server_stops":
		return "server"
	case protocol.EventServiceSuspended, protocol.EventServiceReactivated:
		return "service"
	}
	return ""
}

// needs is the sort of object a step acts on.
func (s Step) needs() string {
	switch s.Do {
	case DoRestart, DoBackup:
		return "server"
	case DoSuspend, DoUnsuspend:
		return "service"
	}
	return ""
}

func (r *Rule) checkSteps(t Trigger) error {
	if len(r.Then) > MaxSteps || len(r.Else) > MaxSteps {
		return ErrSteps
	}
	if len(r.Else) > 0 && len(r.Conds) == 0 {
		return ErrElse
	}
	for _, list := range [][]Step{r.Then, r.Else} {
		for i := range list {
			if err := list[i].check(t); err != nil {
				return err
			}
		}
	}
	if !r.Acts() {
		r.Pause, r.PerDay = 0, 0
		return nil
	}
	r.Pause, r.PerDay = cmp.Or(r.Pause, DefaultPause), cmp.Or(r.PerDay, DefaultDay)
	if r.Pause < minPause || r.Pause > maxWait || r.PerDay < 1 || r.PerDay > maxDay {
		return ErrLimits
	}
	return nil
}

func (s *Step) check(t Trigger) error {
	k, ok := StepKindByID(s.Do)
	if !ok || s.Do == DoCheck && t.Event || len(s.Target) > 300 {
		return ErrStep
	}
	s.Text, s.Args, s.Target = strings.TrimSpace(s.Text), strings.TrimSpace(s.Args), strings.TrimSpace(s.Target)
	if s.Do != DoMessage {
		s.Text = ""
	} else if s.Text == "" || len([]rune(s.Text)) > 500 {
		return ErrStepText
	}
	if s.Do != DoWait {
		s.Minutes = 0
	} else if s.Minutes < 1 || s.Minutes > maxWait {
		return ErrStepWait
	}
	if s.Do != DoJob {
		s.Args, s.Wait = "", false
	} else if s.Args != "" && (len(s.Args) > 2000 || !json.Valid([]byte(s.Args))) {
		return ErrStepArgs
	}
	switch {
	case !s.Acts():
		s.Target, s.Auto = "", false
	case s.Auto && !k.Auto:
		return ErrStepAuto
	case s.Target == "" && (s.Do == DoJob || t.Gives() != s.needs()):
		return ErrStepTarget
	}
	return nil
}

// --- state -----------------------------------------------------------------------

// States of a flow and of its steps.
const (
	FlowRunning = "running"
	FlowDone    = "done"
	FlowStopped = "stopped" // on purpose: see its note
	FlowFailed  = "failed"  // an act did not succeed

	StepAsked   = "asked" // a person must approve
	StepRunning = "running"
	StepDone    = "done"
	StepFailed  = "failed"
	StepUnknown = "unknown" // ordered, its result was not seen
	StepRefused = "refused"
	StepHeld    = "held" // one of the limits
)

// Flow is the run of the steps of a rule, for one object.
type Flow struct {
	ID       string    `json:"id" bson:"_id"`
	Rule     string    `json:"rule" bson:"rule"`
	RuleName string    `json:"rule_name" bson:"rule_name"`
	Trigger  string    `json:"trigger" bson:"trigger"`
	Needs    []string  `json:"needs,omitempty" bson:"needs,omitempty"` // areas of the rule, all of them, to see it
	At       time.Time `json:"at" bson:"at"`
	Ref      string    `json:"ref,omitempty" bson:"ref,omitempty"` // object of the trigger
	Line     string    `json:"line" bson:"line"`                   // what was noticed
	Else     bool      `json:"else,omitempty" bson:"else,omitempty"`

	Steps   []FlowStep `json:"steps" bson:"steps"`
	State   string     `json:"state" bson:"state"`
	Note    string     `json:"note,omitempty" bson:"note,omitempty"` // why it stopped
	Due     time.Time  `json:"due" bson:"due"`                       // when the current step may start
	EndedAt *time.Time `json:"ended_at,omitempty" bson:"ended_at,omitempty"`
	Version int        `json:"version" bson:"version"` // see Store.SaveAutomationFlow
}

// FlowStep is a step and what became of it.
type FlowStep struct {
	Step  `bson:",inline"`
	State string     `json:"state,omitempty" bson:"state,omitempty"` // "" while it waits its turn
	Order string     `json:"order,omitempty" bson:"order,omitempty"` // see Order.ID
	Name  string     `json:"name,omitempty" bson:"name,omitempty"`   // of what it acts on
	Asked bool       `json:"asked,omitempty" bson:"asked,omitempty"` // a person decided
	At    *time.Time `json:"at,omitempty" bson:"at,omitempty"`
	End   *time.Time `json:"end,omitempty" bson:"end,omitempty"`
}

// current is the first step that is not over.
func (f *Flow) current() int {
	return slices.IndexFunc(f.Steps, func(s FlowStep) bool { return s.State == "" || s.State == StepAsked || s.State == StepRunning })
}

// Order is one act asked to the console.
type Order struct {
	ID, Rule, RuleName string
	Do, Target, Name   string
	Args, Reason       string
	Auto, Wait         bool
	Needs              []string // areas to read, to see it
}

// Actions does what the steps ask. Do either starts the act, when it is
// allowed in advance, or asks a person. It is called once per order.
type Actions interface {
	Do(ctx context.Context, o Order) error
	// Outcome is a state of a step; StepUnknown for an order never seen.
	Outcome(ctx context.Context, id string) (string, error)
	// Drop takes back what no person answered yet.
	Drop(ctx context.Context, id, by string) error
	// JobName is the name of a long work, as people read it; "" if unknown.
	JobName(ctx context.Context, target string) string
}

// --- run -------------------------------------------------------------------------

// noticed is one object a rule is about to act on.
type noticed struct{ ref, line string }

// start opens the flows of a branch, and says in the returned lines why it
// did not.
func (e *Engine) start(ctx context.Context, r *Rule, list []noticed, other bool, now time.Time) ([]string, error) {
	steps := r.Then
	if other {
		steps = r.Else
	}
	if len(steps) == 0 || len(list) == 0 || r.Mode == Off {
		return nil, nil
	}
	if r.Mode == Observe {
		var out []string
		for _, n := range list[:min(len(list), maxAtOnce)] {
			out = append(out, "Aurait fait pour "+n.line+" : "+strings.Join(describe(steps, n.ref, e.inv), ", puis "))
		}
		return out, nil
	}
	if len(list) > maxAtOnce && slices.ContainsFunc(steps, Step.Acts) {
		return []string{fmt.Sprintf("Aucune étape lancée : %d éléments concernés d'un coup, c'est sans doute une panne plus large", len(list))}, nil
	}
	open, err := e.Store.AutomationFlows(ctx, r.ID, FlowRunning, time.Time{}, 200)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, n := range list {
		if slices.ContainsFunc(open, func(f Flow) bool { return f.Ref == n.ref && (n.ref != "" || f.Line == n.line) }) {
			out = append(out, "Une suite est déjà en cours pour "+n.line)
			continue
		}
		f := Flow{ID: rand.Text()[:20], Rule: r.ID, RuleName: r.Name, Trigger: r.Trigger, Needs: r.Perms(), At: now.UTC().Truncate(time.Millisecond), Ref: n.ref, Line: n.line, Else: other, State: FlowRunning}
		f.Due = f.At
		for _, s := range steps {
			f.Steps = append(f.Steps, FlowStep{Step: s})
		}
		if err := e.Store.SaveAutomationFlow(ctx, f); err != nil {
			return out, err
		}
	}
	return out, nil
}

// advance moves every open flow as far as it can go now.
func (e *Engine) advance(ctx context.Context, rules []Rule, w world) error {
	open, err := e.Store.AutomationFlows(ctx, "", FlowRunning, time.Time{}, 1000)
	if err != nil || len(open) == 0 {
		return err
	}
	slices.Reverse(open) // oldest first
	recent, err := e.Store.AutomationFlows(ctx, "", "", w.now.Add(-24*time.Hour), 5000)
	if err != nil {
		return err // the limits cannot be judged: nothing is done
	}
	for _, f := range open { // started before, but it may have acted since
		if !slices.ContainsFunc(recent, func(x Flow) bool { return x.ID == f.ID }) {
			recent = append(recent, f)
		}
	}
	var errs []error
	for i := range open {
		f := &open[i]
		var rule *Rule
		if j := slices.IndexFunc(rules, func(r Rule) bool { return r.ID == f.Rule }); j >= 0 {
			rule = &rules[j]
		}
		for range len(f.Steps) + 1 {
			more, err := e.step(ctx, f, rule, w, recent)
			if errors.Is(err, store.ErrConflict) {
				break // someone stopped it: read again at the next pass
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("suite de « %s » : %w", f.RuleName, err))
				break
			}
			for j := range recent {
				if recent[j].ID == f.ID {
					recent[j] = *f
				}
			}
			if !more {
				break
			}
		}
	}
	return errors.Join(errs...)
}

func (e *Engine) save(ctx context.Context, f *Flow) error {
	if err := e.Store.SaveAutomationFlow(ctx, *f); err != nil {
		return err
	}
	f.Version++
	return nil
}

// end closes a flow. say: the team is told why.
func (e *Engine) end(ctx context.Context, f *Flow, r *Rule, state, note string, say bool, now time.Time) error {
	at := now.UTC().Truncate(time.Millisecond)
	f.State, f.Note, f.EndedAt = state, note, &at
	if err := e.save(ctx, f); err != nil {
		return err
	}
	if say && r != nil {
		return e.record(ctx, r, Run{Lines: []string{f.Line, "Suite arrêtée : " + note}, Step: true}, now)
	}
	return nil
}

// step looks at the current step of a flow; more: the next one can be
// looked at now.
func (e *Engine) step(ctx context.Context, f *Flow, r *Rule, w world, recent []Flow) (more bool, err error) {
	now, i := w.now, f.current()
	if i < 0 {
		return false, e.end(ctx, f, r, FlowDone, "", false, now)
	}
	s := &f.Steps[i]
	at := now.UTC().Truncate(time.Millisecond)
	next := func(state string) (bool, error) {
		s.State, s.End, f.Due = state, &at, at
		if s.At == nil {
			s.At = &at
		}
		return true, e.save(ctx, f)
	}
	if s.State == StepAsked || s.State == StepRunning {
		state, err := e.Actions.Outcome(ctx, s.Order)
		if err != nil {
			return false, err
		}
		switch state {
		case StepAsked, StepRunning:
			if state != s.State { // approved: a pause no longer takes it back
				s.State = state
				return false, e.save(ctx, f)
			}
			if s.State == StepAsked && (r == nil || r.Mode != On) {
				if err := e.Actions.Drop(ctx, s.Order, "Cairn"); err != nil {
					return false, err
				}
				s.State = StepRefused
				return false, e.end(ctx, f, r, FlowStopped, "l'automatisation a été mise en pause ou retirée", false, now)
			}
			return false, nil
		case StepDone:
			return next(StepDone)
		}
		s.State, s.End = state, &at
		k, _ := StepKindByID(s.Do)
		what := k.Label + " " + s.Name
		switch state {
		case StepRefused:
			return false, e.end(ctx, f, r, FlowStopped, what+" : demande refusée ou restée sans réponse", false, now)
		case StepUnknown:
			return false, e.end(ctx, f, r, FlowFailed, what+" : résultat inconnu, vérifie avant de recommencer", true, now)
		}
		return false, e.end(ctx, f, r, FlowFailed, what+" : échec", true, now)
	}
	switch {
	case r == nil || r.Mode != On:
		return false, e.end(ctx, f, r, FlowStopped, "l'automatisation a été mise en pause ou retirée", false, now)
	case r.UpdatedAt.After(f.At):
		return false, e.end(ctx, f, r, FlowStopped, "l'automatisation a été modifiée entre-temps", false, now)
	case now.Before(f.Due):
		return false, nil
	case now.Sub(f.Due) > maxLateStep:
		return false, e.end(ctx, f, r, FlowStopped, "Cairn était arrêté au moment de l'étape suivante", true, now)
	}
	switch s.Do {
	case DoWait:
		if s.At == nil {
			s.At, f.Due = &at, at.Add(time.Duration(s.Minutes)*time.Minute)
			return false, e.save(ctx, f)
		}
		return next(StepDone)
	case DoMessage:
		// Written first: a stop in between loses a message rather than
		// repeating what follows.
		if more, err = next(StepDone); err != nil {
			return false, err
		}
		return more, e.record(ctx, r, Run{Lines: []string{f.Line, s.Text}, Step: true}, now)
	case DoCheck:
		return e.check(ctx, f, r, w, next)
	}
	return false, e.act(ctx, f, i, r, w, recent)
}

// check goes on only when a reading made since the previous step still
// shows the problem.
func (e *Engine) check(ctx context.Context, f *Flow, r *Rule, w world, next func(string) (bool, error)) (bool, error) {
	t, _ := TriggerByID(r.Trigger)
	list, _ := facts(r, t, w.inv, w.samples, w.now)
	i := slices.IndexFunc(list, func(x fact) bool { return x.ref == f.Ref })
	if i < 0 || list[i].old || list[i].at.Before(f.Due) {
		if w.now.Sub(f.Due) > maxBlind {
			return false, e.end(ctx, f, r, FlowStopped, "aucune nouvelle mesure, Cairn ne sait pas si le problème est toujours là", true, w.now)
		}
		return false, nil
	}
	if !list[i].on {
		return false, e.end(ctx, f, r, FlowDone, "le problème n'est plus là", false, w.now)
	}
	return next(StepDone)
}

// act judges the limits, then gives the order.
func (e *Engine) act(ctx context.Context, f *Flow, i int, r *Rule, w world, recent []Flow) error {
	s, now := &f.Steps[i], w.now
	k, _ := StepKindByID(s.Do)
	at := now.UTC().Truncate(time.Millisecond)
	hold := func(why string) error {
		s.State, s.At, s.End = StepHeld, &at, &at
		return e.end(ctx, f, r, FlowStopped, k.Label+" : "+why, true, now)
	}
	if e.Actions == nil {
		return hold("cette console ne peut pas agir")
	}
	if w.inv == nil {
		return nil // not read yet
	}
	if s.Target == "" {
		s.Target = f.Ref
	}
	name, ok := TargetName(w.inv, s.Step)
	if !ok {
		return hold("la cible n'existe plus")
	}
	if s.Do == DoJob {
		name = cmp.Or(e.Actions.JobName(ctx, s.Target), name)
	}
	s.Name = name
	if s.Do == DoJob && strings.Contains(s.Args, ObjectArg) {
		if f.Ref == "" {
			return hold("rien de précis à transmettre à l'extension")
		}
		// Valid JSON holds it in strings only.
		ref, _ := json.Marshal(f.Ref)
		s.Args = strings.ReplaceAll(s.Args, ObjectArg, string(ref[1:len(ref)-1]))
	}
	why, tired := limits(recent, r, s.Step, now)
	if why != "" {
		return hold(why)
	}
	auto := s.Auto && !tired
	s.Order, s.At, s.Asked, s.State = rand.Text(), &at, !auto, StepAsked
	if auto {
		s.State = StepRunning
	}
	// Written before the order: a stop in between ends the flow on an
	// unknown result, and gives no second order.
	if err := e.save(ctx, f); err != nil {
		return err
	}
	o := Order{ID: s.Order, Rule: r.ID, RuleName: r.Name, Do: s.Do, Target: s.Target, Name: name, Args: s.Args, Wait: s.Wait, Auto: auto, Needs: f.Needs,
		Reason: "Automatisation « " + r.Name + " » : " + f.Line}
	if err := e.Actions.Do(ctx, o); err != nil {
		e.Logf("automatisation « %s » : %s : %v", r.Name, k.Label, err)
		s.State, s.End = StepFailed, &at
		return e.end(ctx, f, r, FlowFailed, k.Label+" "+name+" : non lancé", true, now)
	}
	if auto {
		return nil
	}
	line := "Accord demandé dans Cairn, page « Demandes à approuver » : " + k.Label + " " + name
	if tired {
		line += " (3 échecs en un jour : Cairn n'agit plus seul)"
	}
	return e.record(ctx, r, Run{Lines: []string{f.Line, line}, Step: true}, now)
}

// limits stops loops: a server that is restarted again and again, two rules
// that undo each other. They count what every rule did on the same target.
// tired: too many failures, a person must be asked.
func limits(recent []Flow, r *Rule, s Step, now time.Time) (why string, tired bool) {
	hour, day, failed := 0, 0, 0
	pause := time.Duration(max(r.Pause, minPause)) * time.Minute
	for _, f := range recent {
		for _, x := range f.Steps {
			if x.Order == "" || x.At == nil {
				continue
			}
			when := *x.At
			if x.End != nil {
				when = *x.End // an approval may come long after the question
			}
			age, same := now.Sub(when), x.Target == s.Target && (x.Do != DoJob || x.Do == s.Do && x.Args == s.Args)
			if x.State != StepRunning && (x.Do == DoBackup) != (s.Do == DoBackup) {
				same = false // "back up, then restart" is no loop
			}
			if x.State == StepAsked {
				if same && x.Do == s.Do {
					return "la même demande attend déjà un accord", false
				}
				continue
			}
			if x.State == StepRefused {
				if same && x.Do == s.Do && f.Rule == r.ID && age < 24*time.Hour {
					return "refusé il y a moins d'un jour", false
				}
				continue
			}
			if age >= 24*time.Hour {
				continue
			}
			if f.Rule == r.ID {
				if age < time.Hour {
					hour++
				}
				if (x.State == StepFailed || x.State == StepUnknown) && when.After(r.UpdatedAt) {
					failed++
				}
			}
			if !same {
				continue
			}
			if x.State == StepRunning || age < pause {
				return "une action vient d'être faite sur la même cible", false
			}
			day++
		}
	}
	switch {
	case day >= max(r.PerDay, 1):
		return fmt.Sprintf("déjà %d action(s) sur la même cible en un jour, le problème est ailleurs", day), false
	case hour >= maxActsHour:
		return fmt.Sprintf("déjà %d actions en une heure pour cette automatisation", hour), false
	}
	return "", failed >= maxFailures
}

// TargetName finds the name of what a step acts on.
func TargetName(inv *core.Inventory, s Step) (string, bool) {
	if s.Do == DoJob {
		return s.Target, s.Target != ""
	}
	if inv == nil {
		return "", false
	}
	if s.needs() == "server" {
		for _, x := range inv.Servers {
			if x.Ref.String() == s.Target {
				return cmp.Or(x.Name, s.Target), true
			}
		}
		return "", false
	}
	for _, x := range inv.Services {
		if x.Ref.String() == s.Target {
			return cmp.Or(x.Name, x.Product, s.Target), true
		}
	}
	return "", false
}

// StopFlow ends a flow a person no longer wants. An act already ordered is
// not undone.
func (e *Engine) StopFlow(ctx context.Context, f Flow, by string) error {
	e.init()
	if f.State != FlowRunning {
		return store.ErrConflict
	}
	at := e.Now().UTC().Truncate(time.Millisecond)
	order := ""
	if i := f.current(); i >= 0 {
		if s := &f.Steps[i]; s.State == StepAsked {
			s.State, s.End, order = StepRefused, &at, s.Order
		}
	}
	f.State, f.Note, f.EndedAt = FlowStopped, "arrêtée par "+by, &at
	if err := e.Store.SaveAutomationFlow(ctx, f); err != nil {
		return err
	}
	if order != "" && e.Actions != nil {
		return e.Actions.Drop(ctx, order, by)
	}
	return nil
}

// describe writes the steps in words, in French like every message.
func describe(steps []Step, ref string, inv *core.Inventory) []string {
	var out []string
	for _, s := range steps {
		switch s.Do {
		case DoMessage:
			out = append(out, "écrire « "+s.Text+" »")
		case DoWait:
			out = append(out, fmt.Sprintf("attendre %d min", s.Minutes))
		case DoCheck:
			out = append(out, "continuer seulement si le problème est toujours là")
		default:
			if s.Target == "" {
				s.Target = ref
			}
			name, ok := TargetName(inv, s)
			if !ok {
				name = "(cible introuvable : la suite s'arrêterait ici)"
			}
			k, _ := StepKindByID(s.Do)
			how := " après l'accord d'une personne"
			if s.Auto {
				how = " sans demander"
			}
			first, rest, _ := strings.Cut(k.Label, " ")
			out = append(out, strings.ToLower(first)+" "+rest+" "+name+how)
		}
	}
	return out
}

// Calm makes a restored database safe to start: it may be a copy, run next
// to the original. The rules that act alone only observe, and no flow goes on.
func Calm(ctx context.Context, st Store, by string, now time.Time) (calmed, stopped int, err error) {
	rules, err := st.AutomationRules(ctx)
	if err != nil {
		return 0, 0, err
	}
	for _, r := range rules {
		if r.Mode != On || !r.Auto() {
			continue
		}
		r.Mode, r.Tried, r.UpdatedAt, r.UpdatedBy = Observe, false, now, by
		if err := st.SaveAutomationRule(ctx, r); err != nil {
			return calmed, stopped, err
		}
		calmed++
	}
	open, err := st.AutomationFlows(ctx, "", FlowRunning, time.Time{}, 10000)
	if err != nil {
		return calmed, 0, err
	}
	for _, f := range open {
		f.State, f.Note, f.EndedAt = FlowStopped, "arrêtée par la restauration d'une sauvegarde", &now
		if err := st.SaveAutomationFlow(ctx, f); err != nil {
			return calmed, stopped, err
		}
		stopped++
	}
	return calmed, stopped, nil
}
