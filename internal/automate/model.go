package automate

import (
	"slices"

	"github.com/kenyrb974/cairn/sdk/protocol"
)

// Model is a rule ready to be adapted: it fills the form, and nothing more.
type Model struct {
	ID, Label, Desc string
	Rule            Rule
}

// Models are offered in the console, in this order.
var Models = []Model{
	{ID: "surcharge", Label: "Machine à bout de souffle", Desc: "Mémoire et processeur hauts en même temps, pendant 15 minutes.",
		Rule: Rule{Trigger: "machine_memory", Threshold: 90, Minutes: 15, Resolved: true, Conds: []Cond{{"ge:cpu_percent", "80"}}}},
	{ID: "sauvegarde", Label: "Sauvegarde ratée sans raison connue", Desc: "Seulement quand tous les systèmes répondent : sinon, la panne explique déjà l'échec.",
		Rule: Rule{Trigger: protocol.EventBackupFailed, Conds: []Cond{{"unless:source_down", ""}}}},
	{ID: "panne", Label: "Panne générale", Desc: "Au moins 3 machines virtuelles arrêtées en même temps, avec un rappel toutes les heures.",
		Rule: Rule{Trigger: "vm_stopped", Resolved: true, Repeat: 1, Conds: []Cond{{"count_ge", "3"}}}},
}

// ModelByID gives the rule of a model, with its name.
func ModelByID(id string) (Rule, bool) {
	i := slices.IndexFunc(Models, func(m Model) bool { return m.ID == id })
	if i < 0 {
		return Rule{}, false
	}
	r := Models[i].Rule
	r.Name, r.Mode, r.Conds = Models[i].Label, On, slices.Clone(r.Conds)
	return r, true
}
