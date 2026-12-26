package web

import "maps"

// catalogueEN translates the catalogues of extensions.
var catalogueEN = map[string]string{
	"Catalogue illisible":    "Unreadable catalogue",
	"Catalogue d'extensions": "Extension catalogue",
	"Voir les catalogues":    "See the catalogues",
	"Pas encore lu":          "Not read yet",
	"Lu le":                  "Read on",
	"Signée par":             "Signed by",
	"Installée":              "Installed",
	"Celle qui est installée n'est pas signée par cette clé.": "The installed one is not signed by this key.",
	"Ce catalogue est vide.":                                  "This catalogue is empty.",
	"Aucun catalogue. Cairn n'en fournit pas : ajoute l'adresse de celui d'un auteur ou d'un hébergeur en qui tu as confiance.": "No catalogue. Cairn provides none: add the address of one from an author or a hosting provider you trust.",
	"Lire les catalogues":                          "Read the catalogues",
	"Adresses des catalogues":                      "Catalogue addresses",
	"Une adresse https:// par ligne, cinq au plus": "One https:// address per line, five at most",
	"Être dans un catalogue ne donne aucun droit : Cairn refuse une archive signée par une autre clé, puis te montre ce que l'extension demande avant de la démarrer.": "Being in a catalogue gives no right: Cairn refuses an archive signed by another key, then shows you what the extension asks for before starting it.",
	"Catalogues enregistrés. Cairn les lit quand tu le demandes.":                                "Catalogues saved. Cairn reads them when you ask.",
	"Le catalogue a changé entre-temps : relis-le, puis recommence.":                             "The catalogue changed in the meantime: read it again, then start over.",
	"Cinq catalogues au plus, une adresse https:// par ligne, sans identifiant ni mot de passe.": "Five catalogues at most, one https:// address per line, without user name or password.",
}

var _ = func() bool { maps.Copy(catalogEN, catalogueEN); return true }()
