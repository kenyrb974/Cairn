package web

import "maps"

// themesEN translates the themes added to the customer portal, and the
// refusals of package brand.
var themesEN = map[string]string{
	"Thèmes ajoutés": "Added themes",
	"Un thème est un fichier de couleurs. Cairn le refuse si un texte y serait difficile à lire.":                                      "A theme is a file of colours. Cairn refuses it if a text would be hard to read in it.",
	"Pars de l'un de ceux de Cairn, change l'id, le nom et les couleurs, puis envoie-le ici. Un thème qui a déjà cet id est remplacé.": "Start from one of Cairn's, change the id, the name and the colours, then send it here. A theme that already has this id is replaced.",
	"Fichier du thème (.json)":                            "Theme file (.json)",
	"Ajouter le thème":                                    "Add the theme",
	"Télécharger":                                         "Download",
	"Télécharger Clarté":                                  "Download Clarity",
	"Télécharger Forêt":                                   "Download Forest",
	"Télécharger Arcade":                                  "Download Arcade",
	"Livré par ta distribution":                           "Shipped by your distribution",
	"Proposé par":                                         "Offered by",
	"Choisis d'abord un fichier.":                         "Choose a file first.",
	"Cette extension ne propose plus ce thème.":           "This extension no longer offers this theme.",
	"Thème ajouté. Choisis-le plus haut pour l'utiliser.": "Theme added. Choose it above to use it.",
	"Thème retiré.":                                       "Theme removed.",
	"Ce thème est utilisé : choisis-en d'abord un autre.": "This theme is in use: choose another one first.",
	"Thème : 16 Ko au plus":                               "Theme: 16 KB at most",
	"Thème : %s au plus":                                  "Theme: %s at most",
	"Thème illisible : %s":                                "Unreadable theme: %s",
	"Thème illisible : du texte suit le JSON":             "Unreadable theme: there is text after the JSON",
	"Thème : id de 32 caractères au plus, en minuscules, chiffres ou tirets":                  "Theme: an id of 32 characters at most, lower case letters, digits or hyphens",
	"Thème : l'id %s est celui d'un thème de Cairn, prends-en un autre":                       "Theme: the id %s is that of a theme of Cairn, take another one",
	"Thème : l'id %s est en double":                                                           "Theme: the id %s is there twice",
	"Thème : un nom de 30 caractères au plus, une description de 120 au plus":                 "Theme: a name of 30 characters at most, a description of 120 at most",
	"Thème : corners entre 0 et %s":                                                           "Theme: corners between 0 and %s",
	"Thème : accent et les treize couleurs de light et de dark sont à remplir, comme #2b59c3": "Theme: accent and the thirteen colours of light and of dark must be filled in, like #2b59c3",
	"Thème : %s se lit mal sur %s en %s (contraste de %s, il faut %s)":                        "Theme: %s is hard to read on %s in %s (contrast of %s, %s is needed)",
}

var _ = func() bool { maps.Copy(catalogEN, themesEN); return true }()
