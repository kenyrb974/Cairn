package web

import "maps"

// capacityEN translates the capacity page. It joins catalogEN before the init
// function of i18n_en.go builds the catalog.
var capacityEN = map[string]string{
	"Place restante":                         "Room left",
	"Mémoire du serveur (Go)":                "Server memory (GB)",
	"Disque du serveur (Go)":                 "Server disk (GB)",
	"Où le mettre ?":                         "Where does it fit?",
	"Mémoire libre":                          "Free memory",
	"Disque libre":                           "Free disk",
	"Serveurs de cette taille":               "Servers of this size",
	"encore vendables, tous nodes confondus": "still sellable, all nodes together",
	"sur %s Go":                              "of %s GB",
	"%s / %s Go":                             "%s / %s GB",
	"Où placer un serveur de %s Go de mémoire et %s Go de disque": "Where to place a server with %s GB of memory and %s GB of disk",
	"Mémoire vendue":      "Memory sold",
	"Disque vendu":        "Disk sold",
	"Allocations libres":  "Free allocations",
	"Il en rentre":        "Fits",
	"Conseillé":           "Recommended",
	"Node en maintenance": "Node under maintenance",
	"inconnue":            "unknown",
	"Aucun node n'a la place pour un serveur de cette taille.":                                                                                                             "No node has room for a server of this size.",
	"Indique des tailles en Go, par exemple 4 et 20.":                                                                                                                      "Enter sizes in GB, for example 4 and 20.",
	"%d serveur sans limite de mémoire ou de disque : il ne compte pas dans le total vendu.":                                                                               "%d server without a memory or disk limit: it does not count in the total sold.",
	"%d serveurs sans limite de mémoire ou de disque : ils ne comptent pas dans le total vendu.":                                                                           "%d servers without a memory or disk limit: they do not count in the total sold.",
	"« Vendu » additionne les limites données aux serveurs dans le panel, pas leur consommation réelle. La place tient compte de la surallocation réglée sur chaque node.": "“Sold” adds up the limits given to the servers in the panel, not their real usage. The room takes the over-allocation set on each node into account.",
	"Une place « inconnue » veut dire que le panel ne donne pas ces chiffres, ou que l'inventaire est plus ancien que cette page : actualise-le.":                          "“Unknown” means that the panel does not give these figures, or that the inventory is older than this page: refresh it.",
}

var _ = func() bool { maps.Copy(catalogEN, capacityEN); return true }()
