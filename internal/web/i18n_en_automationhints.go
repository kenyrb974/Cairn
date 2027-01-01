package web

import "maps"

var automationHintsEN = map[string]string{
	"Proposées d'après ce que Cairn a vu": "Suggested from what Cairn has seen",
	"Rien n'est créé sans toi : « Choisir » remplit le formulaire, que tu peux essayer. Une proposition disparaît quand une automatisation surveille la même chose, même en pause.": "Nothing is created without you: “Choose” fills the form, which you can try. A suggestion goes away once an automation watches the same thing, even a paused one.",
	"« %s » a été redémarré %d fois à la main depuis Cairn en 30 jours.":                                                                                                            "“%s” was restarted %d times by hand from Cairn in 30 days.",
	"« %s » s'est arrêté %d fois sans demande en 30 jours.":                                                                                                                         "“%s” stopped %d times in 30 days without being asked.",
	"« %s » s'est arrêté %d fois avec sa mémoire presque pleine en 30 jours.":                                                                                                       "“%s” stopped %d times with its memory almost full in 30 days.",
	"C'est le cas en ce moment pour : %s.":                                                                                                                                          "This is the case right now for: %s.",
	"%d sauvegarde(s) en échec à la dernière lecture.":                                                                                                                              "%d failed backup(s) at the last reading.",
}

var _ = func() bool { maps.Copy(catalogEN, automationHintsEN); return true }()
