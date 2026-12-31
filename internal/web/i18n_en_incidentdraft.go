package web

import "maps"

var incidentDraftEN = map[string]string{
	"Arrêts sans demande connue":      "Stops without a known order",
	"Bilan proposé":                   "Suggested review",
	"Reprendre dans le bilan":         "Use in the review",
	"Pas encore enregistré":           "Not saved yet",
	"Préparer un brouillon avec l'IA": "Prepare a draft with AI",
	"Résumé pour les clients":         "Summary for customers",
	"Tu relis le texte avant qu'il parte, et le bilan avant qu'il soit gardé.": "You read the text before it is sent, and the review before it is saved.",
	"Brouillon écrit par une IA.":                                              "Draft written by an AI.",
	"Elle n'a vu que le dossier de cet incident. Corrige-le, puis enregistre-le. Ce que tu avais déjà écrit n'a pas changé.": "It only saw this incident's file. Correct it, then save it. What you had already written has not changed.",
	"Suites proposées : coche celles à garder":                                            "Suggested follow-up: tick what you want to keep",
	"Rien n'est encore enregistré : tu corriges et tu choisis sur la page de l'incident.": "Nothing is saved yet: you correct and choose on the page of the incident.",
	"Corrige-le, puis copie-le où tu veux : Cairn ne le publie pas":                       "Correct it, then copy it where you want: Cairn does not publish it",
}

var _ = func() bool { maps.Copy(catalogEN, incidentDraftEN); return true }()
