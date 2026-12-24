package web

import "maps"

// changesEN translates the changes page. It joins catalogEN before the init
// function of i18n_en.go builds the catalog.
var changesEN = map[string]string{
	"Changements":                      "Changes",
	"Ce qui a changé":                  "What changed",
	"Changement":                       "Change",
	"Comparer":                         "Compare",
	"Depuis 24 heures":                 "Last 24 hours",
	"Depuis 7 jours":                   "Last 7 days",
	"Depuis 30 jours":                  "Last 30 days",
	"Tous les changements":             "All changes",
	"Tous les objets":                  "All objects",
	"Nouveau":                          "New",
	"Disparu":                          "Gone",
	"Modifié":                          "Changed",
	"Nouveaux":                         "New",
	"Disparus":                         "Gone",
	"Modifiés":                         "Changed",
	"apparus sur la période":           "appeared over the period",
	"absents du dernier inventaire":    "missing from the latest inventory",
	"statut, échéance, node, adresse…": "status, due date, node, address…",
	"Domaine":                          "Domain",
	"E-mail":                           "Email",
	"L'historique ne remonte pas aussi loin : la comparaison part du plus ancien inventaire gardé.":                              "The history does not go back that far: the comparison starts from the oldest inventory kept.",
	"Sources non comparées, car nouvelles ou en erreur dans l'un des deux inventaires :":                                         "Sources not compared, because they are new or failed in one of the two inventories:",
	"Aucun changement sur cette période.":                                                                                        "No change over this period.",
	"Il faut au moins deux inventaires enregistrés pour comparer.":                                                               "At least two saved inventories are needed to compare.",
	"Ils s'accumulent tout seuls quand la console tourne avec l'actualisation automatique ou une tâche planifiée « inventory ».": "They add up by themselves when the console runs with automatic refresh or a scheduled “inventory” task.",
}

var _ = func() bool { maps.Copy(catalogEN, changesEN); return true }()
