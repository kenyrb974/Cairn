package web

import "maps"

var assistantOffersEN = map[string]string{
	"Actions proposées": "Suggested actions",
	"Rien n'est lancé":  "Nothing has been started",
	"Préparer…":         "Prepare…",
	"Chaque lien ouvre la page habituelle : c'est toi qui vérifies et qui confirmes.": "Each link opens the usual page: you are the one who checks and confirms.",
	"Copier le serveur sur un autre":           "Copy the server to another one",
	"Être prévenu quand sa mémoire est pleine": "Be told when its memory is full",
	"Suivre la procédure":                      "Follow the runbook",
}

var _ = func() bool { maps.Copy(catalogEN, assistantOffersEN); return true }()
