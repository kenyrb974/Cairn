package web

import "maps"

// gearEN translates what concerns iLO, IPMI, SNMP and electricity.
var gearEN = map[string]string{
	"Pannes matérielles":                        "Hardware faults",
	"Alimentation en panne":                     "Power supply failed",
	"Ventilateur en panne":                      "Fan failed",
	"Température anormale":                      "Abnormal temperature",
	"Disque en panne":                           "Disk failed",
	"Mémoire en panne":                          "Memory failed",
	"Processeur en panne":                       "Processor failed",
	"Panne matérielle":                          "Hardware fault",
	"Batterie à remplacer ou presque vide":      "Battery to replace or almost empty",
	"Coupure de courant : sur batterie":         "Power cut: on battery",
	"Onduleurs, prises et switchs":              "UPS, power strips and switches",
	"Consommation":                              "Consumption",
	"consommation":                              "consumption",
	"Consommation électrique":                   "Electricity",
	"l'hôte qui la donne, en ce moment":         "the host that gives it, right now",
	"les %s hôtes qui la donnent, en ce moment": "the %s hosts that give it, right now",
	"en moyenne, %s sur les heures mesurées":    "on average, %s over the measured hours",
	"Une machine consomme trop d'électricité":   "A machine uses too much electricity",
	"Ses watts, donnés par sa carte iLO, IPMI ou Redfish, ou par un onduleur ou une prise en SNMP.": "Its watts, given by its iLO, IPMI or Redfish card, or by a UPS or a power strip over SNMP.",

	"iLO, iDRAC et Redfish": "iLO, iDRAC and Redfish",
	"La consommation électrique, la température du processeur et les pannes de tes serveurs physiques : alimentations, ventilateurs, mémoire. Lues dans leur carte de gestion : iLO 4 ou plus, iDRAC, XClarity, Supermicro.":         "The electricity, processor temperature and faults of your physical servers: power supplies, fans, memory. Read from their management card: iLO 4 or later, iDRAC, XClarity, Supermicro.",
	"Crée sur chaque carte un compte en lecture seule, le même partout (sur iLO, le seul droit « Login »). Cairn ne fait que lire.":                                                                                                  "Create a read-only account on each card, the same everywhere (on iLO, only the “Login” right). Cairn only reads.",
	"La consommation électrique, la température du processeur et les pannes d'alimentation, de ventilateur et de disque des serveurs physiques trop anciens pour Redfish.":                                                           "The electricity, processor temperature and power, fan and disk faults of the physical servers too old for Redfish.",
	"Un compte de niveau « User » suffit. IPMI laisse n'importe qui sur ce réseau récupérer de quoi deviner un mot de passe faible : choisis-en un long, qui ne sert nulle part ailleurs, et garde ces cartes sur un réseau séparé.": "An account with the “User” level is enough. IPMI lets anyone on that network collect what it takes to guess a weak password: choose a long one, used nowhere else, and keep these cards on a separate network.",
	"Les onduleurs, les prises électriques, les switchs et les NAS : watts, passage sur batterie, trafic, et selon l'appareil processeur, mémoire et disque.":                                                                        "UPS, power strips, switches and NAS: watts, running on battery, traffic, and depending on the device processor, memory and disk.",
	"Utilisateur SNMP v3 (vide : v2c)":   "SNMP v3 user (empty: v2c)",
	"Mot de passe v3, ou communauté v2c": "v3 password, or v2c community",
	"En lecture seule. SNMP v2c circule en clair : préfère la version 3, signée et chiffrée (SHA et AES).": "Read-only. SNMP v2c travels in clear text: prefer version 3, signed and encrypted (SHA and AES).",
	"Les appareils répondent : les mesures arrivent dans Mes machines › Performances sous cinq minutes.":   "The devices answer: the measures reach My machines › Performance within five minutes.",

	"Appareils, un par ligne": "Devices, one per line",
	"L'adresse, puis le nom de la machine dans Cairn : ses mesures rejoignent alors celles qu'elle a déjà. Sans nom, l'appareil a sa propre ligne, sauf si Cairn le reconnaît.": "The address, then the name of the machine in Cairn: its measures then join those it already has. Without a name, the device has its own line, unless Cairn recognises it.",
	"Mot de passe de chiffrement v3 (vide : le même)": "v3 encryption password (empty: the same)",
	"Sans autorité à toi, laisse vide : le test affiche l'empreinte du certificat, à ajouter au bout de la ligne de l'appareil.": "Without an authority of your own, leave it empty: the test shows the fingerprint of the certificate, to add at the end of the line of the device.",

	"Aucun appareil ne répond. Vérifie les adresses et le pare-feu, et que le protocole est activé dessus. En SNMP, une mauvaise communauté ne reçoit pas de réponse non plus.": "No device answers. Check the addresses and the firewall, and that the protocol is enabled on them. With SNMP, a wrong community gets no answer either.",
	"Certificat inconnu. Si c'est bien celui de cet appareil, ajoute au bout de sa ligne : %s":                                                                                  "Unknown certificate. If it is that of this device, add at the end of its line: %s",
	"Liste d'appareils invalide : une adresse par ligne, sans https://, puis le nom de la machine si besoin. 60 lignes au plus.":                                                "Invalid list of devices: one address per line, without https://, then the name of the machine if needed. 60 lines at most.",
	"En SNMP v3, chaque mot de passe a au moins 8 caractères.":                                                                                                                  "With SNMP v3, each password has at least 8 characters.",
}

var _ = func() bool { maps.Copy(catalogEN, gearEN); return true }()
