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
	{ID: "rattrapage", Label: "Sauvegarde ratée : en refaire une", Desc: "Une demi-heure après l'échec, Cairn demande ton accord, puis sauvegarde de nouveau ce serveur. Aucune ancienne sauvegarde n'est supprimée.",
		Rule: Rule{Trigger: protocol.EventBackupFailed, Then: []Step{{Do: DoWait, Minutes: 30}, {Do: DoBackup}, {Do: DoMessage, Text: "Nouvelle sauvegarde faite."}}}},
	{ID: "redemarrage", Label: "Serveur plein : le redémarrer après accord", Desc: "Un serveur de client reste plein 30 minutes. Cairn demande ton accord, redémarre, puis vérifie 15 minutes plus tard.",
		Rule: Rule{Trigger: "server_memory", Threshold: 95, Minutes: 30, Then: []Step{{Do: DoRestart}, {Do: DoWait, Minutes: 15}, {Do: DoCheck}, {Do: DoMessage, Text: "Toujours plein après le redémarrage : regarder ce serveur."}}}},
	{ID: "nuit", Label: "La nuit seul, le jour avec accord", Desc: "Même chose, mais entre 22 h et 7 h Cairn redémarre sans demander. Seul un administrateur peut l'activer.",
		Rule: Rule{Trigger: "server_memory", Threshold: 95, Minutes: 30, Conds: []Cond{{"hours", "22:00-07:00"}}, Then: []Step{{Do: DoRestart, Auto: true}}, Else: []Step{{Do: DoRestart}}}},
	{ID: "rechute", Label: "Serveur qui s'arrête sans cesse : le sauvegarder", Desc: "Trois arrêts sans demande en 24 heures. Cairn demande ton accord, sauvegarde le serveur avant qu'il ne s'abîme, puis te dit où regarder.",
		Rule: Rule{Trigger: "server_stops", Threshold: 3, Resolved: true, Then: []Step{{Do: DoBackup}, {Do: DoMessage, Text: "Sauvegarde faite. Regarde ses logs et la page Arrêts et redémarrages."}}}},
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
	r.Then, r.Else = slices.Clone(r.Then), slices.Clone(r.Else)
	return r, true
}
