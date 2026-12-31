package web

import "maps"

// dnsEN translates the domains of a transferred server.
var dnsEN = map[string]string{
	"Domaines du serveur": "Domains of the server",
	"Des noms de domaine mènent à l'ancien serveur, ou ont été changés pour ce transfert.": "Domain names lead to the old server, or were changed for this transfer.",
	"Voir et changer les domaines":   "See and change the domains",
	"Ce qui mène à l'ancien serveur": "What leads to the old server",
	"Choisis la nouvelle adresse de chaque nom. Rien ne change avant que tu confirmes, et Cairn relit chaque enregistrement juste avant de l'écrire.": "Choose the new address of each name. Nothing changes before you confirm, and Cairn reads each record again just before it writes it.",
	"Ce DNS n'est lu que par une extension : change-le chez lui.":                                                                                     "This DNS is only read by an extension: change it there.",
	"Ne pas changer": "Do not change",
	"Ce nom n'est relié à aucun service de façon sûre : vérifie qu'il est bien à ce client.":                                                                                  "This name is not surely tied to a service: check that it belongs to this customer.",
	"Ce nom passe par le proxy de Cloudflare, et y restera.":                                                                                                                  "This name goes through Cloudflare's proxy, and will still do.",
	"La clé de ce DNS doit pouvoir écrire : droit DNS Edit chez Cloudflare, PUT et POST chez OVHcloud. Seule la destination change : le reste de l'enregistrement est gardé.": "The key of this DNS must be able to write: the DNS Edit permission at Cloudflare, PUT and POST at OVHcloud. Only where the record leads changes: the rest of it is kept.",
	"Changer ces domaines": "Change these domains",
	"Cairn ne voit plus aucun domaine de ce client qui mène à l'ancien serveur.": "Cairn no longer sees any domain of this customer that leads to the old server.",
	"Domaines changés":     "Changed domains",
	"Avant":                "Before",
	"Après":                "After",
	"Changé":               "Changed",
	"Remis comme avant":    "Put back",
	"Remettre comme avant": "Put back as before",
	"Chaque nom changé ici mène à nouveau à l'ancien serveur, sauf s'il a été modifié depuis.": "Each name changed here leads to the old server again, unless it was changed since.",
	"Remettre les domaines": "Put the domains back",
	"Les adresses ont changé depuis l'affichage : choisis à nouveau.":                                     "The addresses have changed since the page was shown: choose again.",
	"Choisis au moins un domaine à changer.":                                                              "Choose at least one domain to change.",
	"Aucun nom connu ne mène à %s : change aussi l'adresse de %s, ou crée ce nom dans ton DNS.":           "No known name leads to %s: change the address of %s too, or create that name in your DNS.",
	"Domaines changés. Les joueurs peuvent garder l'ancienne adresse en mémoire encore quelques minutes.": "Domains changed. Players may keep the old address in memory for a few more minutes.",
	"Un domaine n'a pas été changé. Les suivants non plus.":                                               "A domain was not changed. Neither were the next ones.",
	"ce DNS n'est plus relié à Cairn":                                                                     "this DNS is no longer connected to Cairn",
	"Cet enregistrement a changé depuis la dernière collecte : relance une collecte, puis recommence.":    "This record has changed since the last collection: collect again, then start over.",
	"La clé de ce DNS ne peut que lire. Chez Cloudflare, ajoute au jeton le droit DNS en écriture (Edit) ; chez OVHcloud, PUT sur les enregistrements et POST sur refresh.": "The key of this DNS can only read. At Cloudflare, add the DNS permission with Edit to the token; at OVHcloud, PUT on the records and POST on refresh.",
	"Domaines remis comme avant.":            "Domains put back as before.",
	"Tous les domaines n'ont pas été remis.": "Some domains were not put back.",
}

var _ = func() bool { maps.Copy(catalogEN, dnsEN); return true }()
