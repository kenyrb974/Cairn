package web

import "maps"

var paymenterEN = map[string]string{
	"Tes clients, leurs services et les échéances. Les paiements restent dans Paymenter.": "Your customers, their services and due dates. Payments stay in Paymenter.",
	"Clé d'API d'administration, avec View Users, View Services et View Products. Ajoute Update Services pour suspendre depuis Cairn, View Tickets et View Ticket Messages pour voir les tickets. Pour la suspension automatique, coche « Suspendre aussi directement sur le panel » dans les tâches : par son API, Paymenter ne le fait pas lui-même.": "Admin API key, with View Users, View Services and View Products. Add Update Services to suspend from Cairn, View Tickets and View Ticket Messages to see the tickets. To suspend overdue services, also tick “Also suspend directly on the panel” in the tasks: through its API, Paymenter does not do it itself.",
	"La clé d'API ne permet pas de lire les tickets : dans Paymenter, ajoute-lui View Tickets, View Ticket Messages et View Users.": "The API key may not read the tickets: in Paymenter, give it View Tickets, View Ticket Messages and View Users.",
}

var _ = func() bool { maps.Copy(catalogEN, paymenterEN); return true }()
