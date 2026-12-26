package web

import "maps"

// agentsEN translates the page of the agents and the temperatures.
var agentsEN = map[string]string{
	"Un petit programme à installer sur une machine pour voir ses températures et tous ses disques.":                                 "A small program to install on a machine to see its temperatures and all its disks.",
	"Ajoute d'abord tes machines à la main, ou branche Proxmox VE ou un panel : tu choisiras ensuite celles qui reçoivent un agent.": "First add your machines by hand, or connect Proxmox VE or a panel: you will then choose those that get an agent.",
	"L'agent est un petit programme, facultatif, que tu installes sur une machine pour voir ce qu'aucun système branché ne dit : ses températures, tous ses disques, ou tout d'une machine sans Proxmox VE. Il lit et envoie ses mesures chaque minute. Il ne reçoit aucun ordre et n'ouvre aucun port.": "The agent is a small, optional program that you install on a machine to see what no connected system says: its temperatures, all its disks, or everything about a machine without Proxmox VE. It reads and sends its measures every minute. It takes no order and opens no port.",
	"Machines avec un agent":       "Machines with an agent",
	"Dernier relevé":               "Last report",
	"Disques":                      "Disks",
	"Toutes les températures":      "All temperatures",
	"Pas la version de la console": "Not the version of the console",
	"Un tiret dans les températures veut dire que la machine n'en donne pas : c'est normal pour une machine virtuelle.": "A dash in the temperatures means that the machine gives none: this is normal for a virtual machine.",
	"Aucun agent pour l'instant.": "No agent yet.",
	"Ajouter un agent":            "Add an agent",
	"Créer son jeton":             "Create its token",
	"Le jeton ne sert qu'à envoyer les mesures de cette machine. Il n'est affiché qu'une fois, et Cairn n'en garde que l'empreinte.": "The token only serves to send the measures of this machine. It is shown once, and Cairn only keeps its fingerprint.",
	"Aucune machine sans agent. Une machine que Cairn ne connaît pas encore s'ajoute à la main dans":                                 "No machine without an agent. A machine that Cairn does not know yet is added by hand in",
	"L'installer sur la machine": "Install it on the machine",
	"Cette console est ouverte sans HTTPS. L'agent refuse d'y envoyer son jeton, sauf depuis la machine de Cairn elle-même.": "This console is open without HTTPS. The agent refuses to send its token to it, except from the machine of Cairn itself.",
	"Copie sur la machine le même programme": "Copy to the machine the same",
	"que celui de la console, dans":          "program as the one of the console, into",
	". Il faut Linux avec systemd.":          ". It needs Linux with systemd.",
	"En root, lance ces commandes, puis colle le jeton quand la dernière l'attend, suivi de Entrée et Ctrl+D :": "As root, run these commands, then paste the token when the last one waits for it, followed by Enter and Ctrl+D:",
	"Démarre-le :": "Start it:",
	"Pour voir ce qui serait envoyé, sans rien envoyer :": "To see what would be sent, without sending anything:",
	". Guide complet :":                  ". Full guide:",
	"Ne répond plus":                     "No longer answers",
	"Tes machines":                       "Your machines",
	"Choisis une machine dans la liste.": "Choose a machine in the list.",
	"Cette machine a déjà un agent. Révoque-le pour en ajouter un autre.":                    "This machine already has an agent. Revoke it to add another one.",
	"Agent ajouté pour « %s ». Copie son jeton maintenant : il ne sera plus jamais affiché.": "Agent added for “%s”. Copy its token now: it will never be shown again.",
	"Agent révoqué : ses relevés sont refusés. Tu peux le désinstaller de la machine.":       "Agent revoked: its reports are refused. You can uninstall it from the machine.",
	"Processeur trop chaud.":     "Processor too hot.",
	"Disque trop chaud.":         "Disk too hot.",
	"Processeur trop chaud (°C)": "Processor too hot (°C)",
	"Disque trop chaud (°C)":     "Disk too hot (°C)",
	"Température":                "Temperature",
	"Températures":               "Temperatures",
	"Température des disques":    "Temperature of the disks",
	"Disque le plus chaud":       "Hottest disk",
}

var _ = func() bool { maps.Copy(catalogEN, agentsEN); return true }()
