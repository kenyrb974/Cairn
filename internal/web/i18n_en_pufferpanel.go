package web

import "maps"

var pufferpanelEN = map[string]string{
	"Les serveurs de tes clients et tes machines.": "Your customers' servers and your machines.",
	"serveur(s)":                   "server(s)",
	"%d serveur(s)":                "%d server(s)",
	"Identifiant du client OAuth2": "OAuth2 client ID",
	"Secret du client OAuth2":      "OAuth2 client secret",
	"Dans PufferPanel, avec un compte administrateur : ton compte, puis « Clients OAuth2 », et crée un client. Un compte ordinaire ne verrait que ses propres serveurs. Ce client a tous les droits de son compte, mais Cairn ne fait que lire : ni redémarrage, ni suspension (PufferPanel n'en a pas).": "In PufferPanel, with an administrator account: your account, then “OAuth2 clients”, and create a client. An ordinary account would only see its own servers. This client has every right of its account, but Cairn only reads: no restart, and no suspension (PufferPanel has none).",
	"PufferPanel accepte ce client OAuth2, mais son compte n'est pas administrateur : il ne verrait que ses propres serveurs. Crée-le depuis un compte administrateur.":                                                                                                                                   "PufferPanel accepts this OAuth2 client, but its account is not an administrator: it would only see its own servers. Create it from an administrator account.",
}

var _ = func() bool { maps.Copy(catalogEN, pufferpanelEN); return true }()
