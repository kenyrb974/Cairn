package web

import "maps"

var appearanceEN = map[string]string{
	"Connexion · {{brandName}}":                    "Sign in · {{brandName}}",
	"1. Ajoute {{brandName}} dans ton application": "1. Add {{brandName}} to your app",
	"Ouvre ton application d'authentification et tape le code à 6 chiffres de {{brandName}} pour": "Open your authenticator app and type the 6-digit {{brandName}} code for",
	"Apparence":                "Appearance",
	"Nom, couleur et logo":     "Name, colour and logo",
	"celui de la distribution": "the one of the distribution",
	"celui de Cairn":           "the one of Cairn",
	"Ils habillent cette console, la page de statut et l'espace client. Un champ vide garde {{if $d.Dist}}celui de la distribution{{else}}celui de Cairn{{end}}.": "They dress this console, the status page and the customer portal. An empty field keeps {{if $d.Dist}}the one of the distribution{{else}}the one of Cairn{{end}}.",
	"Utiliser ma couleur": "Use my colour",
	"Elle est éclaircie ou foncée s'il le faut, pour rester lisible en thème clair et en thème sombre.": "It is made lighter or darker when needed, to stay readable in the light and dark themes.",
	"Couleur":                                        "Colour",
	"Logo : SVG ou PNG, 256 Ko au plus":              "Logo: SVG or PNG, 256 KB at most",
	"Retirer le logo enregistré":                     "Remove the saved logo",
	"Logo pour le thème sombre, facultatif":          "Logo for the dark theme, optional",
	"Retirer le logo du thème sombre":                "Remove the logo of the dark theme",
	"Icône de l'onglet, facultative : le logo sinon": "Tab icon, optional: the logo otherwise",
	"Retirer l'icône enregistrée":                    "Remove the saved icon",
	"Cette console est livrée avec une distribution : son apparence et ses réglages valent tant que tu n'en choisis pas d'autres ici.": "This console comes with a distribution: its appearance and settings apply until you choose others here.",
	"Extension livrée": "Extension included",
	"Une distribution est un dossier qui garde ton nom, ton logo, tes extensions et tes réglages par défaut. Posé à côté du Cairn public, il en fait ta version, sans toucher au code : tu continues à recevoir les mises à jour.": "A distribution is a folder that holds your name, your logo, your extensions and your default settings. Next to the public Cairn, it makes it your version without touching the code: you keep getting updates.",
	"Le fichier contient l'apparence en cours, la langue, le menu et les tâches automatiques. Il ne contient ni jeton, ni système, ni client, ni la suspension des impayés. Les extensions s'y ajoutent à la main.":                "The file holds the current appearance, the language, the menu and the automatic tasks. It holds no token, no system, no customer and no suspension of unpaid services. Extensions are added to it by hand.",
	"Télécharger ma distribution": "Download my distribution",
	"Installée":                   "Installed",
	"Illisible":                   "Unreadable",
	"Non installée : le détail est dans le journal du serveur cairn web": "Not installed: the detail is in the log of the cairn web server",
	"Apparence enregistrée.":                                                                              "Appearance saved.",
	"L'espace client la reprend en moins d'une minute.":                                                   "The customer portal follows in less than a minute.",
	"Nom invalide : 40 caractères au plus, sur une ligne, sans « : ».":                                    "Invalid name: 40 characters at most, on one line, without “:”.",
	"Couleur invalide : écris-la comme #2b59c3.":                                                          "Invalid colour: write it like #2b59c3.",
	"Image refusée : il faut un fichier SVG ou PNG de 256 Ko au plus, et de 2048 pixels de côté au plus.": "Image refused: it must be an SVG or PNG file of 256 KB at most, and 2048 pixels wide or high at most.",
}

var _ = func() bool { maps.Copy(catalogEN, appearanceEN); return true }()
