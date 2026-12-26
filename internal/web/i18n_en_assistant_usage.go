package web

import "maps"

// assistantUsageEN translates the budget and the log of the assistant.
var assistantUsageEN = map[string]string{
	"Consommation":                "Usage",
	"Voir la consommation":        "See the usage",
	"Changer le budget":           "Change the budget",
	"Demandes envoyées":           "Requests sent",
	"Jetons lus par le modèle":    "Tokens read by the model",
	"Jetons écrits par le modèle": "Tokens written by the model",
	"Jetons ce mois-ci":           "Tokens this month",
	"Budget du mois":              "Budget of the month",
	"Sans limite":                 "No limit",
	"sans limite":                 "no limit",
	"Un jeton est un morceau de mot, l'unité que facturent les fournisseurs. Cairn ne connaît pas leurs prix : compare avec ta facture.": "A token is a piece of a word, the unit that providers bill. Cairn does not know their prices: compare with your invoice.",
	"Une partie est estimée, car le fournisseur n'a pas donné le compte.":                                                                "Part of it is an estimate, because the provider did not give the count.",
	"Par compte et par modèle, ce mois-ci": "Per account and per model, this month",
	"Jetons lus":                           "Tokens read",
	"Jetons écrits":                        "Tokens written",
	"Les mois d'avant":                     "The months before",
	"Les dernières demandes":               "The latest requests",
	"À propos de":                          "About",
	"Test du réglage":                      "Test of the setting",
	"Texte libre":                          "Free text",
	"Jetons lus :":                         "Tokens read:",
	"Jetons écrits :":                      "Tokens written:",
	"C'est une estimation de Cairn.":       "This is an estimate by Cairn.",
	"Le budget de jetons du mois est bientôt atteint.": "The token budget of the month is almost reached.",
	"estimé":      "estimated",
	"Interrompue": "Interrupted",
	"Cairn garde ces lignes environ 13 mois, sans le texte envoyé ni la réponse.":                                                                "Cairn keeps these lines for about 13 months, without the text sent or the answer.",
	"Aucune demande envoyée pour l'instant.":                                                                                                     "No request sent yet.",
	"Budget de jetons par mois, toute l'équipe (vide : sans limite)":                                                                             "Token budget per month, whole team (empty: no limit)",
	"Budget de jetons invalide : écris un nombre entre 1 000 et 1 000 000 000, ou laisse vide pour ne pas mettre de limite.":                     "Invalid token budget: write a number between 1 000 and 1 000 000 000, or leave it empty for no limit.",
	"Le budget de jetons du mois est atteint : l'assistant ne répond plus jusqu'au mois prochain, ou jusqu'à ce qu'un administrateur le change.": "The token budget of the month is reached: the assistant no longer answers until next month, or until an administrator changes it.",
	"Il ne reste pas assez de jetons dans le budget du mois pour cette demande. Un administrateur peut le changer dans la configuration.":        "There are not enough tokens left in the budget of the month for this request. An administrator can change it in the configuration.",
}

var _ = func() bool { maps.Copy(catalogEN, assistantUsageEN); return true }()
