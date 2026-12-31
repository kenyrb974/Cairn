package web

import "maps"

var ticketCaseEN = map[string]string{
	"Ce que Cairn sait déjà":                    "What Cairn already knows",
	"Préparer une réponse avec l'IA":            "Prepare a reply with AI",
	"Important":                                 "Important",
	"À regarder":                                "To look at",
	"Info":                                      "Info",
	"Procédures qui peuvent aider":              "Runbooks that may help",
	"Répond à une anomalie":                     "Answers an anomaly",
	"Mots en commun":                            "Shared words",
	"Réponse proposée au client":                "Suggested reply to the customer",
	"Retour au ticket":                          "Back to the ticket",
	"Service suspendu":                          "Service suspended",
	"Service pas encore livré":                  "Service not delivered yet",
	"Échéance dépassée":                         "Due date passed",
	"Serveur suspendu dans le panel":            "Server suspended in the panel",
	"VPS arrêté":                                "VPS stopped",
	"Processeur presque au maximum":             "Processor almost at its limit",
	"Mémoire presque pleine":                    "Memory almost full",
	"Disque presque plein":                      "Disk almost full",
	"Incident en cours sur sa machine":          "Incident under way on its machine",
	"Maintenance prévue sur sa machine":         "Maintenance planned on its machine",
	"Maintenance en cours sur sa machine":       "Maintenance under way on its machine",
	"Machine en maintenance dans le panel":      "Machine under maintenance in the panel",
	"Ce ticket ne contient aucun texte à lire.": "This ticket holds no text to read.",
	"Rien d'anormal : ni incident, ni anomalie, ni action récente sur ces services.":                     "Nothing unusual: no incident, no anomaly and no recent action on these services.",
	"Ce ticket n'est relié à aucun service : relie-le à un client pour voir ce qui touche ses serveurs.": "This ticket is tied to no service: tie it to a customer to see what affects their servers.",
	"Le ticket ne dit pas de quel service il s'agit : tous ceux du client sont regardés.":                "The ticket does not say which service it is about: all those of the customer are looked at.",
	"Une partie n'a pas pu être lue : cette liste est incomplète.":                                       "Part of it could not be read: this list is incomplete.",
	"Corrige-la, puis copie-la dans le ticket : Cairn ne l'envoie pas":                                   "Correct it, then copy it into the ticket: Cairn does not send it",
}

var _ = func() bool { maps.Copy(catalogEN, ticketCaseEN); return true }()
