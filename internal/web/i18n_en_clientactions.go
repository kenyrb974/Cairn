package web

import "maps"

// clientActionsEN translates the actions customers may do by themselves.
var clientActionsEN = map[string]string{
	"Le serveur a redémarré, puis s'est arrêté tout seul : sa console, sur le panel, dit pourquoi.": "The server restarted, then stopped by itself: its console, on the panel, says why.",
	"Action demandée par un client":                 "Action asked by a customer",
	"Laisser les clients redémarrer leurs serveurs": "Let the customers restart their servers",
	"Cairn le fait tout de suite, sans attendre l'équipe : une fois toutes les cinq minutes par service, dix fois par heure par client. Chaque titulaire choisit les collaborateurs qui le peuvent aussi.": "Cairn does it at once, without waiting for the team: once every five minutes for a service, ten times an hour for a customer. Each account holder chooses which collaborators may do it too.",
}

var _ = func() bool { maps.Copy(catalogEN, clientActionsEN); return true }()
