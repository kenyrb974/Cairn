package automate

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

// Cond is one more thing a rule asks for, on top of its trigger. It is
// judged when the rule is about to tell something, for each object.
type Cond struct {
	Kind  string `json:"kind" bson:"kind"` // see CondKinds
	Value string `json:"value,omitempty" bson:"value,omitempty"`
}

// MaxConds bounds the conditions of a rule.
const MaxConds = 6

// CondKind is one sort of condition. Like the triggers, they are a closed
// list: each one reads as a sentence.
type CondKind struct {
	ID    string
	Group string
	Label string
	Perm  string // area it talks about, when it is not the one of the trigger
	Unit  string
	Value CondValue
}

type CondValue int

const (
	NoValue CondValue = iota
	TextValue
	NumberValue
)

const (
	groupName    = "Ce qui est concerné"
	groupMeasure = "Mesure de la même machine"
	groupOther   = "Au même moment, ailleurs"
)

// CondKinds lists them all, in the order of the console.
var CondKinds = []CondKind{
	{ID: "name_has", Group: groupName, Label: "Le nom contient", Value: TextValue},
	{ID: "name_not", Group: groupName, Label: "Le nom ne contient pas", Value: TextValue},
	{ID: "count_ge", Group: groupName, Label: "Nombre concerné en même temps, au moins", Value: NumberValue},
	{ID: "count_lt", Group: groupName, Label: "Nombre concerné en même temps, moins de", Value: NumberValue},

	{ID: "ge:memory_percent", Group: groupMeasure, Label: "Mémoire, au moins", Unit: "%", Value: NumberValue},
	{ID: "lt:memory_percent", Group: groupMeasure, Label: "Mémoire, moins de", Unit: "%", Value: NumberValue},
	{ID: "ge:cpu_percent", Group: groupMeasure, Label: "Processeur, au moins", Unit: "%", Value: NumberValue},
	{ID: "lt:cpu_percent", Group: groupMeasure, Label: "Processeur, moins de", Unit: "%", Value: NumberValue},
	{ID: "ge:disk_percent", Group: groupMeasure, Label: "Disque, au moins", Unit: "%", Value: NumberValue},
	{ID: "lt:disk_percent", Group: groupMeasure, Label: "Disque, moins de", Unit: "%", Value: NumberValue},

	{ID: "hours", Group: groupOther, Label: "L'heure est entre (exemple : 22:00-07:00)", Value: TextValue},
	{ID: "while:source_down", Group: groupOther, Label: "Un système ne répond plus", Perm: store.PermSources},
	{ID: "unless:source_down", Group: groupOther, Label: "Tous les systèmes répondent", Perm: store.PermSources},
	{ID: "while:node_down", Group: groupOther, Label: "Une machine est arrêtée", Perm: store.PermInfra},
	{ID: "unless:node_down", Group: groupOther, Label: "Aucune machine n'est arrêtée", Perm: store.PermInfra},
	{ID: "while:tunnel_down", Group: groupOther, Label: "Un tunnel est coupé", Perm: store.PermNetwork},
	{ID: "unless:tunnel_down", Group: groupOther, Label: "Aucun tunnel n'est coupé", Perm: store.PermNetwork},
}

// CondKindByID finds a kind.
func CondKindByID(id string) (CondKind, bool) {
	i := slices.IndexFunc(CondKinds, func(k CondKind) bool { return k.ID == id })
	if i < 0 {
		return CondKind{}, false
	}
	return CondKinds[i], true
}

// Fits reports whether a condition makes sense with a trigger: only the
// triggers on measures say which machine to measure.
func (k CondKind) Fits(t Trigger) bool {
	return k.Group != groupMeasure || t.Metric != "" && t.Metric != anyMetric
}

const (
	ErrCond      = UserError("Une des conditions n'existe pas pour ce déclencheur.")
	ErrCondText  = UserError("Écris le texte à chercher dans la condition (100 caractères au plus).")
	ErrCondNum   = UserError("Une condition attend un nombre plus grand que zéro.")
	ErrCondHours = UserError("Écris les heures de la condition ainsi : 22:00-07:00.")
	ErrConds     = UserError("Six conditions au plus.")
)

func condNumber(s string) (float64, error) {
	return strconv.ParseFloat(strings.Replace(strings.TrimSpace(s), ",", ".", 1), 64)
}

func (r *Rule) checkConds(t Trigger) error {
	if len(r.Conds) > MaxConds {
		return ErrConds
	}
	for i := range r.Conds {
		c := &r.Conds[i]
		k, ok := CondKindByID(c.Kind)
		if !ok || !k.Fits(t) {
			return ErrCond
		}
		c.Value = strings.TrimSpace(c.Value)
		switch k.Value {
		case NoValue:
			c.Value = ""
		case TextValue:
			if c.Value == "" || len([]rune(c.Value)) > 100 {
				return ErrCondText
			}
			if from, to, ok := strings.Cut(c.Value, "-"); c.Kind == "hours" && !(ok && hourRe.MatchString(from) && hourRe.MatchString(to) && from != to) {
				return ErrCondHours
			}
		case NumberValue:
			if v, err := condNumber(c.Value); err != nil || !(v > 0 && v <= 1e6) {
				return ErrCondNum
			}
		}
	}
	if len(r.Conds) < 2 {
		r.Any = false
	}
	return nil
}

// Perms are the areas a rule talks about: its trigger, its conditions
// and what its steps name.
func (r *Rule) Perms() []string {
	var out []string
	if t, ok := TriggerByID(r.Trigger); ok {
		out = append(out, t.Perm)
	}
	for _, c := range r.Conds {
		if k, _ := CondKindByID(c.Kind); k.Perm != "" && !slices.Contains(out, k.Perm) {
			out = append(out, k.Perm)
		}
	}
	// A step on a fixed server or service names it.
	for _, s := range slices.Concat(r.Then, r.Else) {
		if k, _ := StepKindByID(s.Do); s.Target != "" && k.Perm != "" && !slices.Contains(out, k.Perm) {
			out = append(out, k.Perm)
		}
	}
	return out
}

// world is what the conditions look at, during one pass.
type world struct {
	inv     *core.Inventory
	samples []Sample
	now     time.Time
	local   time.Time // now, in the time zone of the console
}

// holds judges the conditions for one object. text is its name, or the line
// of an event; count is how many objects are concerned at once. What is not
// known is not met: a condition on a measure Cairn does not have is false.
func (r *Rule) holds(w world, ref, text string, count int) bool {
	if len(r.Conds) == 0 {
		return true
	}
	met := func(c Cond) bool { return c.met(w, ref, text, count) }
	if r.Any {
		return slices.ContainsFunc(r.Conds, met)
	}
	return !slices.ContainsFunc(r.Conds, func(c Cond) bool { return !met(c) })
}

func (c Cond) met(w world, ref, text string, count int) bool {
	has := func() bool { return strings.Contains(strings.ToLower(text), strings.ToLower(c.Value)) }
	op, what, _ := strings.Cut(c.Kind, ":")
	switch op {
	case "name_has":
		return has()
	case "name_not":
		return !has()
	case "hours":
		from, to, _ := strings.Cut(c.Value, "-")
		return (&Rule{From: from, To: to}).allowed(w.local)
	case "while":
		return happens(w, what)
	case "unless":
		return !happens(w, what)
	}
	limit, err := condNumber(c.Value)
	if err != nil {
		return false
	}
	switch op {
	case "count_ge":
		return float64(count) >= limit
	case "count_lt":
		return float64(count) < limit
	}
	i := slices.IndexFunc(w.samples, func(s Sample) bool {
		return s.Ref == ref && strings.TrimPrefix(s.Metric, "server_") == what && w.now.Sub(s.At) <= maxAge
	})
	if i < 0 {
		return false
	}
	if op == "ge" {
		return w.samples[i].Value >= limit
	}
	return op == "lt" && w.samples[i].Value < limit
}

// happens tells that the state of another trigger is true somewhere.
func happens(w world, trigger string) bool {
	t, ok := TriggerByID(trigger)
	if !ok {
		return false
	}
	list, _ := facts(&Rule{}, t, w.inv, w.samples, w.now)
	return slices.ContainsFunc(list, func(f fact) bool { return f.on && !f.old })
}

// concerned counts the objects in the state of the rule.
func concerned(list []fact) (n int) {
	for _, f := range list {
		if f.on && !f.old {
			n++
		}
	}
	return n
}
