package web

import "maps"

var pufferpanelEN = map[string]string{
	"Les serveurs de tes clients et tes machines.":           "Your customers' servers and your machines.",
	"Le panel installe ce serveur : attends qu'il ait fini.": "The panel is installing this server: wait until it is done.",
	"serveur(s)":                   "server(s)",
	"%d serveur(s)":                "%d server(s)",
	"Identifiant du client OAuth2": "OAuth2 client ID",
	"Secret du client OAuth2":      "OAuth2 client secret",
	"Dans PufferPanel, avec un compte administrateur : ton compte, puis « Clients OAuth2 », et crée un client. Un compte ordinaire ne verrait que ses propres serveurs. Ce client a tous les droits de son compte. Cairn s'en sert pour lire, et pour redémarrer un serveur quand quelqu'un le confirme. Il ne suspend pas : PufferPanel n'a pas de suspension.": "In PufferPanel, with an administrator account: your account, then “OAuth2 clients”, and create a client. An ordinary account would only see its own servers. This client has every right of its account. Cairn uses it to read, and to restart a server when someone confirms it. It does not suspend: PufferPanel has no suspension.",
	"PufferPanel accepte ce client OAuth2, mais son compte n'est pas administrateur : il ne verrait que ses propres serveurs. Crée-le depuis un compte administrateur.":                                                                                                                                                                                          "PufferPanel accepts this OAuth2 client, but its account is not an administrator: it would only see its own servers. Create it from an administrator account.",
}

var _ = func() bool { maps.Copy(catalogEN, pufferpanelEN); return true }()
