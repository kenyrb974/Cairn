package web

import "maps"

// impactEN translates the impact page. It joins catalogEN before the init
// function of i18n_en.go builds the catalog.
var impactEN = map[string]string{
	"En cas de panne":                     "If it goes down",
	"Clients touchés":                     "Affected customers",
	"avec au moins un serveur en service": "with at least one running server",
	"Serveurs arrêtés":                    "Servers down",
	"%d déjà suspendu(s), non compté(s)":  "%d already suspended, not counted",
	"dont %d non reliés à la facturation": "%d of them not linked to billing",
	"Nodes de panel sur cet hôte":         "Panel nodes on this host",
	"Trouvés par le nom de leur VM ou conteneur. Un node dont la VM porte un autre nom manque dans cette liste.": "Found by the name of their VM or container. A node whose VM has another name is missing from this list.",
	"Aucun node de panel reconnu sur cet hôte.":                                                                  "No panel node recognised on this host.",
	"E-mails à prévenir": "Emails to notify",
	"À coller en copie cachée (Cci). Cairn n'envoie rien. Les serveurs déjà suspendus ne sont pas comptés.": "Paste them as blind copies (Bcc). Cairn sends nothing. Servers already suspended are not counted.",
	"Aucun client à prévenir.": "No customer to notify.",
	"Télécharger en CSV":       "Download as CSV",
	"Serveurs sur ce node":     "Servers on this node",
	"Serveurs concernés":       "Servers concerned",
}

var _ = func() bool { maps.Copy(catalogEN, impactEN); return true }()
