package web

import "maps"

var fossbillingEN = map[string]string{
	"Clé d'API d'un compte d'équipe, dont le groupe peut voir les clients, les commandes et les factures, et gérer les transactions (FOSSBilling n'a pas de droit pour seulement les lire). Ajoute la gestion des commandes pour suspendre depuis Cairn, et la lecture du support pour voir les tickets. Pour la suspension automatique, coche « Suspendre aussi directement sur le panel » dans les tâches : FOSSBilling ne connaît pas les panels de jeu.": "API key of a staff account whose group may view clients, orders and invoices, and manage transactions (FOSSBilling has no right to only read them). Add managing orders to suspend from Cairn, and viewing support to see the tickets. To suspend overdue services, also tick “Also suspend directly on the panel” in the tasks: FOSSBilling does not know the game panels.",
	"La clé d'API ne permet pas de lire les tickets : dans FOSSBilling, donne au groupe de son compte le droit de voir le support.": "The API key may not read the tickets: in FOSSBilling, give the group of its account the right to view support.",
}

var _ = func() bool { maps.Copy(catalogEN, fossbillingEN); return true }()
