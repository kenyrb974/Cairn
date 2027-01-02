package web

import "maps"

// statusFiguresEN translates the figures of the status page (see impactEN).
var statusFiguresEN = map[string]string{
	// Page
	"Mesures prises chaque minute, dernière lecture le": "Measured every minute, last read on",
	"durée :":                         "duration:",
	"Disponibilité globale":           "Overall availability",
	"Tous les services de cette page": "All the services on this page",
	"Temps disponible":                "Time available",
	"Temps indisponible":              "Time unavailable",
	"Pannes":                          "Outages",
	"Temps de réponse":                "Response time",
	"90 jours":                        "90 days",
	"12 mois":                         "12 months",
	"mesuré depuis le":                "measured since",
	"aucun":                           "none",
	"promis par mois":                 "promised each month",
	"mesuré ce mois-ci":               "measured this month",
	"Statistiques techniques":         "Technical figures",
	"Mesurées toutes les 5 minutes":   "Measured every 5 minutes",
	"24 h :":                          "24 h:",
	"30 jours :":                      "30 days:",
	"en moyenne,":                     "on average,",
	"au plus haut":                    "at most",
	"Services opérationnels":          "Services up",
	"Serveurs hébergés":               "Hosted servers",
	"Machines en ligne":               "Machines online",
	"12 derniers mois":                "Last 12 months",
	"90 derniers jours":               "Last 90 days",
	"Voir les 12 derniers mois":       "See the last 12 months",
	"Revenir aux 90 derniers jours":   "Back to the last 90 days",
	"Rien à signaler sur les 12 derniers mois.": "Nothing to report over the last 12 months.",
	"Moyenne des services affichés. Les pannes qui se chevauchent comptent pour une seule. Les maintenances et le temps non mesuré ne comptent pas.": "Average of the services shown. Outages that overlap count as one. Maintenance and time that was not measured do not count.",

	"Actualisée chaque minute": "Updated every minute",
	"Liens de bas de page":     "Footer links",

	"Services surveillés":       "Monitored services",
	"Voir chaque service":       "See each service",
	"sur 90 jours":              "over 90 days",
	"Regrouper":                 "Group",
	"Aucune panne":              "No outage",
	"Pannes mesurées":           "Measured outages",
	"Détectées automatiquement": "Detected automatically",
	"Un trait par jour. Plus la partie colorée est haute, plus le problème a duré.": "One line per day. The taller the coloured part, the longer the problem lasted.",

	// Console
	"Adresse de ton site (facultatif)":                               "Address of your site (optional)",
	"Un lien en haut de la page y ramène tes visiteurs.":             "A link at the top of the page takes your visitors back to it.",
	"Adresse du site : écris-la en entier, comme https://exemple.fr": "Address of the site: write it in full, like https://example.com",
	"Ce que la page montre aussi":                                    "What the page also shows",
	"De 24 heures à 12 mois : temps disponible, pannes, durée moyenne, et temps de réponse des adresses surveillées. Pour y ajouter ce que tu promets, coche « Publier sur la page de statut » dans un": "From 24 hours to 12 months: time available, outages, average length, and response time of the watched addresses. To add what you promise, tick “Publish on the status page” in a",
	"engagement":    "commitment",
	"Chiffres clés": "Key figures",
	"Services opérationnels, nombre de serveurs hébergés, machines en ligne.":                                     "Services up, number of hosted servers, machines online.",
	"Processeur, mémoire, stockage et réseau des nodes et des VM affichés, sous le nom que tu leur as donné ici.": "Processor, memory, storage and network of the nodes and VMs shown, under the name you gave them here.",
	"Publier sur la page de statut": "Publish on the status page",
	"Tes visiteurs y lisent son nom, la disponibilité promise, celle du mois en cours et si l'engagement est tenu.": "Your visitors read its name, the promised availability, that of the current month and whether the commitment is kept.",
}

var _ = func() bool { maps.Copy(catalogEN, statusFiguresEN); return true }()
