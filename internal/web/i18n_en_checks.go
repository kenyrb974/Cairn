package web

import "maps"

// checksEN is the part of the English catalog for the addresses to watch.
var checksEN = map[string]string{
	"Surveillance": "Monitoring",
	"Les sites, ports et noms DNS que Cairn contacte chaque minute, pour te prévenir quand ils ne répondent plus.": "The sites, ports and DNS names that Cairn contacts every minute, to warn you when they stop answering.",

	"Adresse surveillée en panne":                                         "Watched address down",
	"Aucun canal ne reçoit les messages « Adresse surveillée en panne ».": "No channel takes the “Watched address down” messages.",
	"Adresses surveillées":                                                "Watched addresses",
	"Vérifiées chaque minute, disponibilité sur 90 jours":                 "Checked every minute, availability over 90 days",
	"Réponse":      "Answer",
	"réponse HTTP": "HTTP answer",
	"À confirmer à la prochaine vérification": "To be confirmed at the next check",
	"Aucune adresse surveillée":               "No watched address",
	"Cairn peut contacter chaque minute un site, un port ou un nom DNS, et te prévenir quand il ne répond plus.": "Every minute Cairn can contact a site, a port or a DNS name, and warn you when it stops answering.",
	"Ajouter une surveillance": "Add an address",
	"Les vérifications partent de la machine de Cairn. Si elle est sur le même réseau que tes serveurs, elle ne voit pas une coupure entre Internet et chez toi. Une adresse peut aussi alimenter la": "The checks start from Cairn's machine. If it is on the same network as your servers, it does not see a cut between the Internet and your place. An address can also feed the",
	"page de statut": "status page",

	"Page web (HTTP)": "Web page (HTTP)",
	"La page répond, avec le bon code et le bon texte.": "The page answers, with the right code and the right text.",
	"Port (TCP)": "Port (TCP)",
	"Quelque chose répond sur ce port : serveur de jeu Minecraft, SSH, base de données.": "Something answers on this port: Minecraft game server, SSH, database.",
	"Nom (DNS)": "Name (DNS)",
	"Le nom donne une réponse, et la bonne si tu l'écris.": "The name gives an answer, and the right one if you type it.",

	"Nouvelle surveillance":                                          "New watched address",
	"Code HTTP attendu (vide : toute page qui marche)":               "Expected HTTP code (empty: any page that works)",
	"Texte que la page doit contenir (facultatif)":                   "Text the page must hold (optional)",
	"Nom ou adresse IP, puis port":                                   "Name or IP address, then port",
	"Type d'enregistrement":                                          "Record type",
	"Réponse attendue (vide : n'importe laquelle)":                   "Expected answer (empty: any)",
	"Serveur DNS à interroger (vide : celui de la machine de Cairn)": "DNS server to ask (empty: the one of Cairn's machine)",
	"Compter comme perturbé au-delà de (millisecondes, facultatif)":  "Count as disrupted above (milliseconds, optional)",
	"Une panne est annoncée après deux échecs de suite.":             "An outage is announced after two failures in a row.",

	"Surveillance enregistrée. Premier résultat dans une minute au plus.": "Address saved. First result within a minute.",
	"Surveillance retirée.": "Address removed.",
	"La page de statut s'en sert : change d'abord ce que vérifie le composant.":                     "The status page uses it: first change what the component checks.",
	"200 adresses surveillées au plus.":                                                             "200 watched addresses at most.",
	"Donne un nom, de 80 caractères au plus.":                                                       "Give a name, of 80 characters at most.",
	"Choisis ce qu'il faut vérifier : une page web, un port ou un nom DNS.":                         "Choose what to check: a web page, a port or a DNS name.",
	"Écris une adresse complète, par exemple https://panel.exemple.fr. Pas de mot de passe dedans.": "Type a full address, for example https://panel.example.com. No password in it.",
	"Écris un nom ou une adresse IP puis un port, par exemple jeu.exemple.fr:25565.":                "Type a name or an IP address then a port, for example game.example.com:25565.",
	"Écris un nom de domaine, par exemple exemple.fr.":                                              "Type a domain name, for example example.com.",
	"Le code HTTP attendu va de 100 à 599.":                                                         "The expected HTTP code goes from 100 to 599.",
	"Le texte attendu tient sur une ligne, de 300 caractères au plus.":                              "The expected text fits on one line, of 300 characters at most.",
	"Le serveur DNS à interroger s'écrit avec son adresse IP, par exemple 1.1.1.1.":                 "The DNS server to ask is written with its IP address, for example 1.1.1.1.",
	"La lenteur va de 1 à 9000 millisecondes. Laisse vide pour ne pas la surveiller.":               "The slowness goes from 1 to 9000 milliseconds. Leave empty not to watch it.",

	"ce nom ne donne aucune réponse DNS":                   "this name gives no DNS answer",
	"connexion refusée, rien n'écoute là":                  "connection refused, nothing listens there",
	"pas de réponse en 10 secondes":                        "no answer within 10 seconds",
	"certificat ou chiffrement refusé":                     "certificate or encryption refused",
	"le texte attendu n'est pas dans la page":              "the expected text is not in the page",
	"la réponse DNS attendue n'y est pas":                  "the expected DNS answer is not there",
	"adresse que Cairn ne contacte jamais":                 "address that Cairn never contacts",
	"trop de redirections":                                 "too many redirects",
	"connexion impossible":                                 "connection impossible",
	"Cairn lui-même n'a plus Internet : rien n'est mesuré": "Cairn itself has lost the Internet: nothing is measured",
}

var _ = func() bool { maps.Copy(catalogEN, checksEN); return true }()
