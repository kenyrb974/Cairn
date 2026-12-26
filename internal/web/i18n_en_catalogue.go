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
	"Lire les catalogues":     "Read the catalogues",
	"Adresses des catalogues": "Catalogue addresses",
	"Une adresse https:// ou github:propriétaire/dépôt/fichier.json par ligne, cinq au plus":                                                                           "One https:// address or github:owner/repository/file.json per line, five at most",
	"Être dans un catalogue ne donne aucun droit : Cairn refuse une archive signée par une autre clé, puis te montre ce que l'extension demande avant de la démarrer.": "Being in a catalogue gives no right: Cairn refuses an archive signed by another key, then shows you what the extension asks for before starting it.",
	"Catalogues enregistrés. Cairn les lit quand tu le demandes.":                                                                                                      "Catalogues saved. Cairn reads them when you ask.",
	"Le catalogue a changé entre-temps : relis-le, puis recommence.":                                                                                                   "The catalogue changed in the meantime: read it again, then start over.",
	"Cinq catalogues au plus, un par ligne : une adresse https:// sans identifiant ni mot de passe, ou github:propriétaire/dépôt/fichier.json.":                        "Five catalogues at most, one per line: an https:// address without user name or password, or github:owner/repository/file.json.",

	"Dépôts GitHub privés":      "Private GitHub repositories",
	"Jeton enregistré":          "Token saved",
	"Jeton GitHub":              "GitHub token",
	"Remplacer le jeton GitHub": "Replace the GitHub token",
	"Un jeton « fine-grained », en lecture seule (Contents : Read-only), limité aux dépôts de tes extensions.":                                 "A fine-grained, read-only token (Contents: Read-only), limited to the repositories of your extensions.",
	"Il est chiffré avec cairn.key et n'est envoyé qu'à GitHub, pour lire un catalogue, installer une extension ou chercher ses mises à jour.": "It is encrypted with cairn.key and only sent to GitHub, to read a catalogue, install an extension or look for its updates.",
	"Effacer le jeton":         "Delete the token",
	"Jeton GitHub enregistré.": "GitHub token saved.",
	"Jeton GitHub effacé.":     "GitHub token deleted.",
	"Ce n'est pas un jeton GitHub : il commence par github_pat_ ou ghp_.": "This is not a GitHub token: it starts with github_pat_ or ghp_.",
}

var _ = func() bool { maps.Copy(catalogEN, catalogueEN); return true }()
