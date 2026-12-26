package web

import "maps"

// handoversEN translates the page of the services given to another customer.
var handoversEN = map[string]string{
	"Cessions de services": "Services given away",
	"Cessions":             "Services given away",
	"à faire":              "to do",
	"Les services qu'un client donne à un autre, une fois que les deux sont d'accord.": "The services a customer gives to another, once both agree.",
	"Attend le client qui reçoit": "Waits for the receiving customer",
	"Attend le client qui cède":   "Waits for the giving customer",
	"Annulée par un client":       "Cancelled by a customer",
	"Les clients ne peuvent pas commencer de cession : cela s'ouvre dans": "Customers cannot start one: this is opened in",
	"Déjà au nouveau client":        "Already the new customer's",
	"À":                             "To",
	"Acceptée par":                  "Accepted by",
	"Absent de la dernière lecture": "Missing from the last reading",
	"Ouvrir le service":             "Open the service",
	"Confirmée le":                  "Confirmed on",
	"Vérifie qu'il ne reste pas de facture impayée sur ce service.":                    "Check that no invoice is left unpaid for this service.",
	"Change le client du service dans ta facturation.":                                 "Change the customer of the service in your billing system.",
	"Change le propriétaire du serveur dans le panel et retire les accès de l'ancien.": "Change the owner of the server in the panel and remove the access of the former one.",
	"Rafraîchis les données de Cairn, puis termine ici.":                               "Refresh the data of Cairn, then finish here.",
	"Cairn ne change rien dans ces systèmes. L'espace client suit la facturation : l'ancien client ne voit plus le service dès que Cairn a relu qu'il a changé de titulaire.": "Cairn changes nothing in these systems. The customer portal follows the billing: the former customer stops seeing the service as soon as Cairn has read that its holder changed.",
	"C'est fait, même si la dernière lecture ne donne pas encore ce service au nouveau client":                                                                                "It is done, even if the last reading does not give this service to the new customer yet",
	"Marquer comme faite":                  "Mark as done",
	"Réponse, que les deux clients liront": "Answer, which both customers will read",
	"Refuser la cession":                   "Refuse",
	"Aucune cession à faire.":              "Nothing to do.",
	"Autres cessions":                      "Others",
	"Exiger la double authentification":    "Require two-factor authentication",
	"Un client qui entre avec son mot de passe doit l'activer avant d'ouvrir une autre page. Une connexion externe suit les règles de son service.": "A customer who signs in with a password must turn it on before opening another page. An external sign-in follows the rules of its service.",
	"Double authentification : elle n'est pas disponible sur cette installation":                                                                    "Two-factor authentication: not available on this installation",
	"Laisser les clients céder un service à un autre client":                                                                                        "Let customers give a service to another customer",
	"Les deux donnent leur accord dans leur espace, puis la cession arrive dans":                                                                    "Both agree in their portal, then it arrives in",
	": quelqu'un de l'équipe change le titulaire dans la facturation et le panel.":                                                                  ": someone of the team changes the holder in the billing system and the panel.",
	"Cession terminée. Les deux clients le voient dans leur espace.":                                                                                "Done. Both customers see it in their portal.",
	"Cession refusée. Les deux clients voient ta réponse dans leur espace.":                                                                         "Refused. Both customers see your answer in their portal.",
	"La dernière lecture ne donne pas ce service au nouveau client : rafraîchis les données, ou coche la case":                                      "The last reading does not give this service to the new customer: refresh the data, or tick the box",
	"Écris une réponse pour les deux clients, 1000 caractères au plus.":                                                                             "Write an answer for both customers, 1000 characters at most.",
}

var _ = func() bool { maps.Copy(catalogEN, handoversEN); return true }()
