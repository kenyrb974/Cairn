package web

import "maps"

// searchEN translates the search page. It joins catalogEN before the init
// function of i18n_en.go builds the catalog.
var searchEN = map[string]string{
	"Rechercher dans toute la console": "Search the whole console",
	"Recherche":                        "Search",
	"Client, IP:port, domaine…":        "Customer, IP:port, domain…",
	"Nom, e-mail, domaine, adresse IP (avec ou sans port), plage 203.0.113.0/24, numéro ou UUID":                              "Name, email, domain, IP address (with or without port), range 203.0.113.0/24, number or UUID",
	"Un seul champ pour retrouver un client, un service, un serveur, une VM ou un domaine.":                                   "One field to find a customer, a service, a server, a VM or a domain.",
	"Pour un signalement d'abus ou un ticket, colle l'adresse reçue : la page dit à qui elle est dans le dernier inventaire.": "For an abuse report or a ticket, paste the address you were given: the page says who holds it in the latest inventory.",
	"À qui est cette adresse ?":  "Who holds this address?",
	"Dans le dernier inventaire": "In the latest inventory",
	"Plusieurs serveurs partagent cette adresse : ajoute le port (203.0.113.10:25565) pour n'en garder qu'un.": "Several servers share this address: add the port (203.0.113.10:25565) to keep only one.",
	"Aucun serveur n'a ce port dans l'inventaire : voici tous ceux de l'adresse.":                              "No server has this port in the inventory: here is every server on the address.",
	"Aucun serveur ni service n'a cette adresse dans le dernier inventaire.":                                   "No server or service has this address in the latest inventory.",
	"Domaines":            "Domains",
	"Machines virtuelles": "Virtual machines",
	"Machine virtuelle":   "Virtual machine",
	"1 suggestion":        "1 suggestion",
	"%s suggestions":      "%s suggestions",
	"Tout voir":           "See all",
	"Aucun résultat.":     "No results.",
	"Vérifie l'orthographe, ou essaie une partie du nom, de l'e-mail ou de l'adresse.": "Check the spelling, or try part of the name, email or address.",
}

var _ = func() bool { maps.Copy(catalogEN, searchEN); return true }()
