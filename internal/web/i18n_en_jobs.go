package web

import "maps"

// jobsEN translates the long works.
var jobsEN = map[string]string{
	"Opérations":           "Operations",
	"Opération":            "Operation",
	"Opérations récentes":  "Recent operations",
	"Import des paiements": "Payment import",
	"Derniers imports":     "Latest imports",
	"Paiements reçus":      "Payments received",
	"Factures impayées":    "Unpaid invoices",
	"%d ajoutée(s), %d déjà inscrite(s), %d sans machine identifiée. Laissées de côté : %d dans une autre monnaie que l'euro, %d payée(s) avec le solde du client": "%d added, %d already recorded, %d without an identified machine. Left out: %d in another currency than the euro, %d paid with the customer's credit",
	"%d ajoutée(s), %d déjà inscrite(s), %d sans machine identifiée":                                                                                               "%d added, %d already recorded, %d without an identified machine",
	"Demandée le":             "Requested on",
	"Demandée par":            "Requested by",
	"Par":                     "By",
	"Étape":                   "Step",
	"Étapes":                  "Steps",
	"Terminée":                "Finished",
	"Arrêtée":                 "Stopped",
	"Arrêtée par":             "Stopped by",
	"Commencée le":            "Started on",
	"Finie le":                "Ended on",
	"À faire":                 "To do",
	"Avancement":              "Progress",
	"Arrêter":                 "Stop",
	"Arrêt en cours":          "Stopping",
	"Reprendre ce qui manque": "Resume what is missing",
	"Relancer":                "Run again",
	"Travail":                 "Work",
	"Travail d'une extension": "Work of an extension",
	"Travail de l'extension":  "Work of the extension",
	"Cairn garde les opérations terminées 90 jours.":                                                       "Cairn keeps ended operations for 90 days.",
	"Aucune opération pour l'instant.":                                                                     "No operation yet.",
	"La page se met à jour toute seule, et tu peux la quitter : l'opération continue.":                     "The page updates by itself, and you can leave it: the operation goes on.",
	"Rien ne commence. Aucun Cairn ne fait le travail de fond de cette base en ce moment, ou il s'arrête.": "Nothing starts. No Cairn does the background work of this database right now, or it is stopping.",
	"Cette opération est déjà en cours : la voici.":                                                        "This operation is already under way: here it is.",
	"Arrêt demandé : ce qui est déjà fait est gardé.":                                                      "Stop requested: what is already done is kept.",
	"Demande enregistrée : l'opération reprend.":                                                           "Request saved: the operation goes on.",
	"Cette opération a changé entre-temps : voici où elle en est.":                                         "This operation changed meanwhile: here is where it stands.",
}

var _ = func() bool { maps.Copy(catalogEN, jobsEN); return true }()
