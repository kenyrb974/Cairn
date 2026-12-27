package web

import "maps"

// proposalsEN translates the actions proposed by extensions.
var proposalsEN = map[string]string{
	"Demandes à approuver": "Requests to approve",
	"Ce que tes extensions te proposent de faire. Rien ne se fait sans ton accord.": "What your extensions suggest you do. Nothing happens without your approval.",
	"En attente": "Waiting",
	"Motif":      "Reason",
	"Demandée":   "Requested",
	"Close le":   "Closes on",
	"Examiner":   "Review",
	"Refuser":    "Refuse",
	"Le motif d'une extension vient d'un programme : vérifie-le avant d'approuver. « Examiner » ouvre la page habituelle de l'action, où tu confirmes toi-même.": "The reason of an extension comes from a program: check it before approving. “Review” opens the usual page of the action, where you confirm yourself.",
	"Aucune demande en attente.":       "No request is waiting.",
	"Déjà traitées":                    "Already handled",
	"Résultat":                         "Result",
	"Suspendre le service":             "Suspend the service",
	"Réactiver le service":             "Reactivate the service",
	"Redémarrer le serveur":            "Restart the server",
	"Résultat à vérifier":              "To check",
	"Faite":                            "Done",
	"Approuvée, puis échec":            "Approved, then failed",
	"Refusée":                          "Refused",
	"Sans réponse, close":              "No answer, closed",
	"Demande d'une extension":          "Request of an extension",
	"Voir les demandes":                "See the requests",
	"Une action attend ton accord.":    "An action is waiting for your approval.",
	"%d actions attendent ton accord.": "%d actions are waiting for your approval.",
	"Demande refusée. Elle ne pourra pas être refaite avant demain.":                                                                                          "Request refused. It cannot be made again before tomorrow.",
	"Cette demande n'attend plus de réponse : quelqu'un a déjà décidé, ou elle est trop ancienne.":                                                            "This request no longer waits for an answer: someone already decided, or it is too old.",
	"Te proposer de suspendre ou réactiver un service, ou de redémarrer un serveur, parmi ce qu'elle peut voir. Rien ne se fait sans l'accord d'une personne": "Suggest that you suspend or reactivate a service, or restart a server, among what it can see. Nothing happens without a person's approval",
}

var _ = func() bool { maps.Copy(catalogEN, proposalsEN); return true }()
