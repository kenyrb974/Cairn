package web

import "maps"

var backupCheckEN = map[string]string{
	"Vérification des sauvegardes : écris un nombre de Go entre 1 et %d.":                                                          "Checking the backups: enter a number of GB from 1 to %d.",
	"Vérifier les sauvegardes des serveurs":                                                                                        "Check the backups of the servers",
	"Lit en entier la dernière sauvegarde de chaque serveur de jeu, sans rien restaurer. Une archive abîmée devient une anomalie.": "Reads the last backup of each game server to its end, without restoring anything. A damaged archive becomes an issue.",
	"Vérification des sauvegardes":                                                                                                 "Checking the backups",
	"Voir les sauvegardes":                                                                                                         "See the backups",
	"Cairn relit d'abord ce qu'il n'a jamais vérifié. Un stockage externe peut faire payer ce qui est lu : la limite ci-dessous arrête la tâche, le reste attend le passage suivant.": "Cairn first reads what it never checked. An outside storage may bill what is read: the limit below stops the task, the rest waits for the next run.",
	"Lecture par passage (Go)": "Read per run (GB)",
	"Lecture complète":         "Full reading",
	"Cairn relit la dernière sauvegarde de chaque serveur de jeu jusqu'au bout, sans rien restaurer": "Cairn reads the last backup of each game server to its end, without restoring anything",
	"Serveurs dont la dernière sauvegarde a été lue en entier :":                                     "Servers whose last backup was read to its end:",
	"Sauvegarde du": "Backup of",
	"Lue le":        "Read on",
	"Résultat":      "Result",
	"Abîmée":        "Damaged",
	"Non lue":       "Not read",
	"Aucune lecture pour l'instant : la tâche passera à l'heure prévue.":                              "Nothing read yet: the task will run at its time.",
	"Désactivée. Elle s'allume dans les tâches de Cairn : « Vérifier les sauvegardes des serveurs ».": "Turned off. Turn it on in the tasks of Cairn: “Check the backups of the servers”.",
	"Lue par Cairn le": "Read by Cairn on",
	"Elle est plus grande que ce que la tâche peut lire en un passage.":                     "It is larger than what the task may read in one run.",
	"La lecture a été arrêtée avant la fin.":                                                "The reading was stopped before the end.",
	"Le fichier est coupé avant sa fin.":                                                    "The file is cut before its end.",
	"Son contenu ne correspond plus à ce qui a été enregistré.":                             "Its content no longer matches what was saved.",
	"cette source de sauvegardes n'est plus là":                                             "this backup source is gone",
	"le panel de ce serveur n'est plus là":                                                  "the panel of this server is gone",
	"Le panel l'annonce, mais son fichier n'est plus là où il était gardé.":                 "The panel lists it, but its file is no longer where it was kept.",
	"La clé n'a pas le droit de lire cette sauvegarde.":                                     "The key may not read this backup.",
	"Le panel refuse pour l'instant : serveur suspendu, en installation ou en maintenance.": "The panel refuses for now: server suspended, being installed or under maintenance.",
	"Le système qui la garde est en panne, ou injoignable.":                                 "The system that keeps it is down, or cannot be reached.",
	"Le fichier est vide.":                                                                  "The file is empty.",
}

var _ = func() bool { maps.Copy(catalogEN, backupCheckEN); return true }()
