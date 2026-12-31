package web

import "maps"

var settingsChecksEN = map[string]string{
	"Réglé, mais sans l'effet attendu":                                                    "Set, but without the expected effect",
	"« %s » répond, mais refuse la lecture : vérifie sa clé et ses droits.":               "“%s” answers but refuses to be read: check its key and its rights.",
	"« %s » n'a pas de clé client : Cairn ne peut ni mesurer ni redémarrer ses serveurs.": "“%s” has no client key: Cairn can neither measure nor restart its servers.",
	"Aucune alerte ne part quand un système ne répond plus.":                              "No alert is sent when a system stops answering.",
	"Aucune alerte ne part quand une action de Cairn échoue.":                             "No alert is sent when an action of Cairn fails.",
	"Aucune alerte ne part pour une anomalie critique.":                                   "No alert is sent for a critical anomaly.",
	"%d administrateur(s) sans double authentification : %s.":                             "%d administrator(s) without two-factor sign-in: %s.",
	"L'automatisation « %s » écrit sur une alerte qui n'existe plus : %s.":                "The automation “%s” writes to an alert that no longer exists: %s.",
}

var _ = func() bool { maps.Copy(catalogEN, settingsChecksEN); return true }()
