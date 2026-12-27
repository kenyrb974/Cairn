package web

import "maps"

// dependEN translates the dependency map and what the page of a machine
// says about it. See performanceEN.
var dependEN = map[string]string{
	"Carte des dépendances": "Dependency map",
	"Chaque machine est sous celle qui la porte. Si une machine s'arrête, tout ce qui est en dessous s'arrête aussi.":     "Each machine is under the one that carries it. If a machine stops, everything below it stops too.",
	"Un node de panel est rangé sous sa VM quand il porte le même nom qu'elle. Sinon, il est à part, en bas de la liste.": "A panel node is placed under its VM when both have the same name. Otherwise it is apart, at the bottom of the list.",
	"Aucune machine dans l'inventaire.": "No machine in the inventory.",
	"Node de panel":                     "Panel node",
	"Conteneur":                         "Container",
	"Arrêtée":                           "Stopped",
	"Hors ligne":                        "Offline",
	"En maintenance":                    "In maintenance",
	"Incidents et maintenances":         "Incidents and maintenance",
	"Ici, sur ce qui porte cette machine et sur ce qu'elle porte": "Here, on what carries this machine and on what it carries",
	"Fonctionne grâce à":                                         "Runs thanks to",
	"Si l'une s'arrête, cette machine s'arrête aussi":            "If one of them stops, this machine stops too",
	"Ce qu'elle porte":                                           "What it carries",
	"Un node de panel est reconnu quand sa VM porte le même nom": "A panel node is recognised when its VM has the same name",
	"Aucun node de panel reconnu ici.":                           "No panel node recognised here.",
	"Ajouter d'autres machines":                                  "Add other machines",
	"Choisir les machines concernées":                            "Choose the machines involved",
	"Machines concernées":                                        "Machines involved",
	"Visible dans la console seulement, jamais par tes clients.": "Visible in the console only, never by your customers.",
	"Disque à vérifier":                                          "Disk to check",
	"Matériel":                                                   "Hardware",
	"Numéro de série":                                            "Serial number",
	"Usure":                                                      "Wear",
	"Santé":                                                      "Health",
	"Disque dur":                                                 "Hard disk",
	"En panne annoncée":                                          "Failure announced",
	"Bonne":                                                      "Good",
	"Inconnue":                                                   "Unknown",
	"Aucun disque vu par Proxmox.":                               "No disk seen by Proxmox.",
	"Proxmox n'a pas donné la liste des disques. Vérifie que le jeton a le rôle PVEAuditor sur « / ».": "Proxmox did not give the list of the disks. Check that the token has the PVEAuditor role on “/”.",
	"Disque d'un hôte qui s'annonce en panne":                                                          "Disk of a host that announces its failure",
	"SSD d'un hôte usé à 90 % ou plus":                                                                 "SSD of a host worn at 90% or more",
	"Sauvegarde à vérifier":                                                                            "Backup to check",
	"Domaines qui mènent ici":                                                                          "Domains that lead here",
	"Les {{len $d.Hosts}} premiers sur {{$d.HostTotal}}":                                               "The first {{len $d.Hosts}} of {{$d.HostTotal}}",
	"Ils ne répondent plus si cette machine s'arrête":                                                  "They stop answering if this machine stops",
	"Celle de la machine, et celles en retard ou en échec sur ce qu'elle porte":                        "The machine's own, and those late or failed on what it carries",
	"Toutes les sauvegardes suivies ici sont à jour.":                                                  "All the backups followed here are up to date.",
}

var _ = func() bool { maps.Copy(catalogEN, dependEN); return true }()
