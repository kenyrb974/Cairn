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
	"stockage %s injoignable : ses sauvegardes ne sont pas comptées": "storage %s unreachable: its backups are not counted",
}

var _ = func() bool { maps.Copy(catalogEN, keptEN); return true }()
