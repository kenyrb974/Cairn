package web

import "maps"

var menuEN = map[string]string{
	"Menu":                   "Menu",
	"Afficher le menu":       "Show the menu",
	"Pages du menu":          "Pages of the menu",
	"Général":                "General",
	"Raccourcis":             "Shortcuts",
	"À surveiller":           "To watch",
	"Statut et annonces":     "Status and notices",
	"Rentabilité et prix":    "Profit and prices",
	"Factures clients":       "Customer invoices",
	"Paiements et banque":    "Payments and bank",
	"Machines et place":      "Machines and room left",
	"Performances et logs":   "Performance and logs",
	"Serveurs et transferts": "Servers and transfers",
	"Tes hôtes : les machines que tu possèdes ou loues.":                "Your hosts: the machines you own or rent.",
	"Les serveurs vendus à tes clients. Ils tournent sur tes machines.": "The servers sold to your customers. They run on your machines.",
	"Les noms et les adresses qui mènent à tes serveurs.":               "The names and addresses that lead to your servers.",
	"Qui ils sont, ce qu'ils ont, et ce que tu leur montres.":           "Who they are, what they have, and what you show them.",
	"L'argent qui entre et qui sort.":                                   "The money coming in and going out.",
	"Comment Cairn marche, et qui y a accès.":                           "How Cairn works, and who has access to it.",
	"Outils reliés":       "Linked tools",
	"Pages du même sujet": "Pages on the same subject",
	"Toutes les pages":    "All pages",
	"Tu ne sais pas où aller ? Voici à quoi sert chaque page.": "Not sure where to go? Here is what each page is for.",
	"Décoche ce que ton équipe n'utilise pas. Une page cachée reste ouverte par son adresse et par les liens des autres pages : pour en interdire l'accès, change les rôles dans": "Untick what your team does not use. A hidden page still opens by its address and by the links of other pages: to forbid it, change the roles in",
	"Des liens vers tes autres outils, en bas du menu, pour toute l'équipe : ta boutique, ton panel, ta documentation.":                                                           "Links to your other tools, at the bottom of the menu, for the whole team: your shop, your panel, your documentation.",
	"Vide une ligne pour la retirer.":                     "Empty a line to remove it.",
	"Reprendre le menu de la distribution":                "Go back to the menu of the distribution",
	"Remettre le menu d'origine":                          "Put the original menu back",
	"Menu enregistré.":                                    "Menu saved.",
	"Menu d'origine remis.":                               "Original menu put back.",
	"Une page à cacher est inconnue.":                     "A page to hide is unknown.",
	"Dix liens au plus.":                                  "Ten links at most.",
	"Un lien a besoin d'un nom de 30 caractères au plus.": "A link needs a name of 30 characters at most.",
	"L'adresse d'un lien commence par https:// ou http://, sans identifiant ni mot de passe.": "The address of a link starts with https:// or http://, without user name or password.",
}

var _ = func() bool { maps.Copy(catalogEN, menuEN); return true }()
