package web

import "maps"

// logsEN translates the logs page and the settings of its source.
var logsEN = map[string]string{
	"Logs": "Logs",
	"Chercher une erreur ou un mot dans les journaux de tes machines et de leurs services.":              "Find an error or a word in the logs of your machines and their services.",
	"Serveurs, machines, logs, réseau et page de statut. Ne voit ni les fiches clients ni les chiffres.": "Servers, machines, logs, network and status page. Sees neither customer records nor figures.",
	"Logs des machines": "Machine logs",
	"Brancher Loki":     "Connect Loki",
	"Branche Loki, l'outil libre qui rassemble les logs de tes machines, pour chercher dedans ici.": "Connect Loki, the open source tool that gathers the logs of your machines, to search them here.",

	"Les logs demandent un compte.": "Logs need an account.",
	"Ils contiennent des données personnelles : Cairn doit savoir qui les lit. Crée ton compte avec": "They hold personal data: Cairn must know who reads them. Create your account with",
	", puis connecte-toi.":                 ", then sign in.",
	"Aucun système de logs n'est branché.": "No log system is connected.",
	"Cairn cherche dans Loki, là où tes machines envoient déjà leurs logs, et n'en garde aucune copie. Guide d'installation :": "Cairn searches in Loki, where your machines already send their logs, and keeps no copy. Installation guide:",

	"Texte cherché": "Text to find",
	"Lignes":        "Lines",
	"Chercher":      "Search",
	"Dates précises et données personnelles": "Exact dates and personal data",
	"Début, avec « Entre deux dates »":       "Start, with “Between two dates”",
	"Fin (vide : maintenant)":                "End (empty: now)",
	"Afficher adresses IP, e-mails et noms":  "Show IP addresses, e-mails and names",
	"15 dernières minutes":                   "Last 15 minutes",
	"Dernière heure":                         "Last hour",
	"6 dernières heures":                     "Last 6 hours",
	"24 dernières heures":                    "Last 24 hours",
	"7 derniers jours":                       "Last 7 days",
	"30 derniers jours":                      "Last 30 days",
	"Entre deux dates":                       "Between two dates",
	"Toutes les lignes":                      "All lines",
	"Erreurs":                                "Errors",
	"Erreurs et avertissements":              "Errors and warnings",
	"Toutes les machines":                    "All machines",
	"Tous les services":                      "All services",

	"Lignes trouvées, les plus récentes d'abord": "Lines found, newest first",
	"Où":    "Where",
	"Ligne": "Line",
	"Voir ce qui s'est passé juste avant et juste après":                                     "See what happened just before and just after",
	"Aucune ligne ne correspond.":                                                            "No line matches.",
	"Essaie une période plus longue ou moins de mots : chaque ligne doit les contenir tous.": "Try a longer period or fewer words: each line must contain them all.",
	"{{len $d.Lines}} ligne(s) sur cette page, {{$d.Hidden}} valeur(s) masquée(s)":           "{{len $d.Lines}} line(s) on this page, {{$d.Hidden}} value(s) hidden",
	"Lignes plus anciennes": "Older lines",
	"Les mots de passe et jetons reconnus sont toujours masqués, mais aucun masquage n'est parfait : relis avant de copier une ligne ailleurs. Chaque recherche est notée dans l'historique : qui, quand et sur quelle machine, sans le texte cherché.": "Recognised passwords and tokens are always hidden, but no masking is perfect: read a line again before copying it elsewhere. Each search is written to the history: who, when and on which machine, without the text searched.",

	"Trop de recherches à la suite : attends quelques secondes.":             "Too many searches in a row: wait a few seconds.",
	"Écris la date et l'heure de début, et celles de fin si tu en veux une.": "Enter the start date and time, and the end if you want one.",
	"La fin doit venir après le début.":                                      "The end must come after the start.",
	"Une recherche couvre 30 jours au plus : rapproche les deux dates.":      "A search covers at most 30 days: bring the two dates closer.",
	"Le texte cherché est trop long : garde quelques mots.":                  "The text to find is too long: keep a few words.",
	"Ce système n'est pas joignable pour l'instant.":                         "This system cannot be reached for now.",
	"Loki refuse cette recherche, souvent parce qu'elle porte sur trop de lignes : choisis une machine, un service ou une période plus courte.": "Loki refuses this search, often because it covers too many lines: choose a machine, a service or a shorter period.",
	"Loki n'a pas fini à temps : choisis une machine, un service ou une période plus courte.":                                                   "Loki did not finish in time: choose a machine, a service or a shorter period.",
	"L'historique des actions est injoignable : la recherche n'est pas affichée, car elle doit y être notée.":                                   "The action history cannot be reached: the search is not shown, because it must be written there.",

	"La recherche dans les logs de tes machines. Cairn les lit dans Loki au moment de la recherche et n'en garde aucune copie.": "Search in the logs of your machines. Cairn reads them in Loki when you search and keeps no copy.",
	"Utilisateur (facultatif)":           "User (optional)",
	"Mot de passe ou jeton (facultatif)": "Password or token (optional)",
	"Laisse l'utilisateur et le mot de passe vides si Loki est sur la même machine que Cairn. Ailleurs, l'adresse doit être en https, protégée par un mot de passe. Installation pas à pas : docs/LOGS.md.": "Leave the user and the password empty if Loki runs on the same machine as Cairn. Elsewhere, the address must use https and be protected by a password. Step by step installation: docs/LOGS.md.",
	"Étiquette de la machine (vide : trouvée par Cairn)":                                                 "Machine label (empty: found by Cairn)",
	"Étiquette du service (vide : trouvée par Cairn)":                                                    "Service label (empty: found by Cairn)",
	"Espace Loki, si tu en as plusieurs (facultatif)":                                                    "Loki tenant, if you have several (optional)",
	"Loki répond : la recherche est prête dans Mes machines › Logs.":                                     "Loki answers: the search is ready in My machines › Logs.",
	"Étiquette ou espace Loki invalide : une étiquette s'écrit sans accent ni espace, par exemple host.": "Invalid Loki label or tenant: a label has no accent or space, for example host.",
	"aucun log reçu par Loki depuis 24 heures":                                                           "no log received by Loki for 24 hours",
}

var _ = func() bool { maps.Copy(catalogEN, logsEN); return true }()
