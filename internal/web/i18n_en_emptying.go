package web

import "maps"

// emptyingEN translates the page of the machines to empty.
var emptyingEN = map[string]string{
	"Machines à vider": "Machines to empty",
	"Les machines peu utilisées, et où iraient leurs serveurs si tu en vidais une.": "The machines that do little, and where their servers would go if you emptied one.",
	"Écris un nombre entier de 0 à 50 pour la place à garder libre.":                "Write a whole number from 0 to 50 for the room to keep free.",
	"Machines peu utilisées": "Machines that do little",
	"Moins de {{num $d.QuietCPU}} % de processeur et de {{num $d.QuietMemory}} % de mémoire en moyenne, sur {{num $d.Days}} jours":                                                     "Less than {{num $d.QuietCPU}}% of processor and {{num $d.QuietMemory}}% of memory on average, over {{num $d.Days}} days",
	"Aucune machine mesurée n'est peu utilisée. Seuil : moins de {{num $d.QuietCPU}} % de processeur et de {{num $d.QuietMemory}} % de mémoire en moyenne, sur {{num $d.Days}} jours.": "No measured machine does little. Threshold: less than {{num $d.QuietCPU}}% of processor and {{num $d.QuietMemory}}% of memory on average, over {{num $d.Days}} days.",
	"Il faut au moins sept jours de mesures d'une machine pour dire si elle est peu utilisée.":                                                                                         "It takes at least seven days of measures of a machine to say whether it does little.",
	"Jours mesurés":              "Days measured",
	"au plus haut : {{.CPUMax}}": "at most: {{.CPUMax}}",
	"au plus haut : {{.Peak}}":   "at most: {{.Peak}}",
	"Si tu en vidais une":        "If you emptied one",
	"Ses serveurs iraient sur les autres machines du même panel": "Its servers would go to the other machines of the same panel",
	"Peut être vidé":             "Can be emptied",
	"{{money .Cost}} par mois":   "{{money .Cost}} per month",
	"Déjà vide":                  "Already empty",
	"Pas en entier":              "Not entirely",
	"Sans place : {{num .Left}}": "Without room: {{num .Left}}",
	"Actualise l'inventaire pour connaître la taille des serveurs": "Refresh the inventory to know the size of the servers",
	"Voir le plan": "See the plan",
	"Vider {{print (or .Node.Name .Node.FQDN)}}": "Empty {{print (or .Node.Name .Node.FQDN)}}",
	"Tout trouve une place":                      "Everything finds a place",
	"Irait sur":                                  "Would go to",
	"Reste ici":                                  "Stays here",
	"Préparer la copie":                          "Prepare the copy",
	"Taille inconnue":                            "Unknown size",
	"Sans limite sur le panel : il peut remplir n'importe quelle machine":          "Without a limit on the panel: it can fill any machine",
	"Aucune autre machine de ce panel n'a la place":                                "No other machine of this panel has the room",
	"avant : %s Go de mémoire, %s Go de disque":                                    "before: %s GB of memory, %s GB of disk",
	"Les autres machines, après":                                                   "The other machines, afterwards",
	"Serveurs reçus":                                                               "Servers received",
	"Dans quel ordre":                                                              "In which order",
	"Mets le node en maintenance":                                                  "Put the node in maintenance",
	"sur le panel, pour qu'il ne reçoive plus de serveur.":                         "on the panel, so that it takes no new server.",
	"Copie chaque serveur":                                                         "Copy each server",
	", un par un. L'ancien reste intact tant que tu ne le supprimes pas toi-même.": ", one by one. The old one stays untouched until you delete it yourself.",
	"Vérifie chaque copie":                                                         "Check each copy",
	", relie son service et change ses domaines : son adresse n'est plus la même. Préviens le client avant.": ", link its service and change its domains: its address is no longer the same. Tell the customer first.",
	"Supprime les anciens serveurs":                            "Delete the old servers",
	"sur le panel quand tout marche. Cairn ne le fait jamais.": "on the panel once everything works. Cairn never does it.",
	"Un plan, pas un ordre : rien ne bouge tant que tu n'as pas lancé une copie. Il compte les limites données aux serveurs, pas ce qu'ils utilisent, et ne regarde ni le modèle du processeur ni la distance avec les joueurs.": "A plan, not an order: nothing moves until you start a copy. It counts the limits given to the servers, not what they use, and looks at neither the processor model nor the distance to the players.",
}

var _ = func() bool { maps.Copy(catalogEN, emptyingEN); return true }()
