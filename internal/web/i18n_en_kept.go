package web

import "maps"

var keptEN = map[string]string{
	"Aucune anomalie dans ce qui a pu être lu.": "No issue in what could be read.",
	": données du":                        ": data of",
	", la dernière fois qu'il a répondu.": ", the last time it answered.",
	"Données du":                          "Data of",
	silentText:                            "Its system did not answer the last reading: what Cairn shows is from before, and it does not act on it. Refresh the inventory once this system answers again.",
	"Le système de ce serveur ne répond pas : attends qu'il soit revenu, puis recommence.": "The system of this server does not answer: wait until it is back, then try again.",
	"lecture incomplète": "incomplete reading",
	"aucune VM visible : il manque au jeton le droit VM.Audit (rôle PVEAuditor)":    "no VM can be seen: the token lacks the VM.Audit right (role PVEAuditor)",
	"aucun domaine visible : compte vide, ou il manque au jeton le droit Zone Read": "no domain can be seen: the account is empty, or the token lacks the Zone Read right",
	"tunnels non lus : il manque au jeton le droit Cloudflare Tunnel Read":          "tunnels not read: the token lacks the Cloudflare Tunnel Read right",
	"aucune machine : ce Prometheus ne lit ni node_exporter ni windows_exporter":    "no machine: this Prometheus reads neither node_exporter nor windows_exporter",
	"stockage %s injoignable : ses sauvegardes ne sont pas comptées":                "storage %s unreachable: its backups are not counted",
}

var _ = func() bool { maps.Copy(catalogEN, keptEN); return true }()
