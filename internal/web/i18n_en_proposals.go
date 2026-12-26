package web

import "maps"

// proposalsEN translates the actions proposed by extensions.
var proposalsEN = map[string]string{
	"Demandes à approuver": "Requests to approve",
	"Ce que tes extensions te proposent de faire. Rien ne se fait sans ton accord.": "What your extensions suggest you do. Nothing happens without your approval.",
	"En attente":                  "Waiting",
	"Motif donné par l'extension": "Reason given by the extension",
	"Demandée":                    "Requested",
	"Close le":                    "Closes on",
	"Examiner":                    "Review",
	"Refuser":                     "Refuse",
	"Le motif vient d'un programme : vérifie-le avant d'approuver. « Examiner » ouvre la page habituelle de l'action, où tu confirmes toi-même.": "The reason comes from a program: check it before approving. “Review” opens the usual page of the action, where you confirm yourself.",
	"Aucune demande en attente.":              "No request is waiting.",
	"Déjà traitées":                           "Already handled",
	"Résultat":                                "Result",
	"Suspendre le service":                    "Suspend the service",
	"Réactiver le service":                    "Reactivate the service",
	"Redémarrer le serveur":                   "Restart the server",
	"Résultat à vérifier":                     "To check",
	"Faite":                                   "Done",
	"Approuvée, puis échec":                   "Approved, then failed",
	"Refusée":                                 "Refused",
	"Sans réponse, close":                     "No answer, closed",
	"Demande d'une extension":                 "Request of an extension",
	"Voir les demandes":                       "See the requests",
	"Une extension te propose une action.":    "An extension suggests an action.",
	"Des extensions te proposent %d actions.": "Extensions suggest %d actions.",
	"Demande refusée. L'extension ne pourra pas la refaire avant demain.":                                                                                     "Request refused. The extension cannot make it again before tomorrow.",
	"Cette demande n'attend plus de réponse : quelqu'un a déjà décidé, ou elle est trop ancienne.":                                                            "This request no longer waits for an answer: someone already decided, or it is too old.",
	"Te proposer de suspendre ou réactiver un service, ou de redémarrer un serveur, parmi ce qu'elle peut voir. Rien ne se fait sans l'accord d'une personne": "Suggest that you suspend or reactivate a service, or restart a server, among what it can see. Nothing happens without a person's approval",
}

var _ = func() bool { maps.Copy(catalogEN, proposalsEN); return true }()
