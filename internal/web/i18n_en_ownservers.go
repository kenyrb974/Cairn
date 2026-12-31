package web

import "maps"

// ownServersEN translates the servers nobody pays for.
var ownServersEN = map[string]string{
	"Environnement de test": "Test environment",
	"Serveur interne":       "Internal server",
	"Interne ou de test":    "Internal or for tests",
	"À quoi il sert":        "What it is for",
	"Gardé jusqu'au":        "Kept until",
	"Date passée : supprime-le sur le panel, ou garde-le plus longtemps": "Past date: delete it on the panel, or keep it longer",
	"Copie de":                    "Copy of",
	"Recopier depuis l'original…": "Copy again from the original…",
	"Un service est relié à ce serveur : il est vendu, cette indication ne sert plus.": "A service is linked to this server: it is sold, this no longer matters.",
	"Changer à quoi il sert":       "Change what it is for",
	"Ce serveur n'est pas vendu ?": "Is this server not sold?",
	"Copie de (facultatif)":        "Copy of (optional)",
	"Gardé jusqu'au (facultatif)":  "Kept until (optional)",
	"Après cette date, Cairn le signale de nouveau comme serveur sans service.": "After this date, Cairn reports it again as a server without a service.",
	"Note (facultatif)":                                               "Note (optional)",
	"Rien de particulier":                                             "Nothing special",
	"La date de fin est illisible.":                                   "The end date cannot be read.",
	"Le serveur d'origine n'est plus dans l'inventaire.":              "The original server is no longer in the inventory.",
	"Dis à quoi sert ce serveur : interne, ou environnement de test.": "Say what this server is for: internal, or a test environment.",
	"C'est un environnement de test":                                  "It is a test environment",
	"Cairn ne le signale pas comme serveur sans service, et peut le recopier depuis l'original.": "Cairn does not report it as a server without a service, and can copy it again from the original.",
	"Pour un environnement de test : après cette date, Cairn te rappelle qu'il existe encore.":   "For a test environment: after this date, Cairn reminds you that it still exists.",
}

var _ = func() bool { maps.Copy(catalogEN, ownServersEN); return true }()
