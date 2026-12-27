package web

import "maps"

// clientActionsEN translates the actions customers may do by themselves.
var clientActionsEN = map[string]string{
	"Le serveur a redémarré, puis s'est arrêté tout seul : sa console, sur le panel, dit pourquoi.":                                                                                                 "The server restarted, then stopped by itself: its console, on the panel, says why.",
	"Le serveur s'est arrêté et n'est pas reparti pour l'instant : sa console, sur le panel, dit pourquoi.":                                                                                         "The server stopped and has not come back for now: its console, on the panel, says why.",
	"Laisser les clients sauvegarder leurs serveurs":                                                                                                                                                "Let the customers back up their servers",
	"Par leur panel, tant que celui-ci permet une sauvegarde de plus : une toutes les dix minutes par service, cinq par heure par client. Ils peuvent aussi en protéger une contre la suppression.": "Through their panel, as long as it allows one more backup: one every ten minutes for a service, five an hour for a customer. They can also protect one from deletion.",
	"Laisser les clients télécharger leurs sauvegardes":                                                                                                                                             "Let the customers download their backups",
	"Le lien vient du panel et ne marche que quelques minutes. Le fichier part directement de la machine du serveur, ou du stockage des sauvegardes.":                                               "The link comes from the panel and only works for a few minutes. The file comes straight from the machine of the server, or from where backups are stored.",
	"Laisser les clients restaurer leurs sauvegardes":                                                                                                                                               "Let the customers restore their backups",
	"Le serveur s'arrête et ses fichiers sont remplacés par ceux de la sauvegarde. Le client doit le confirmer.":                                                                                    "The server stops and its files are replaced with those of the backup. The customer must confirm it.",
	"Supprimer pour de bon les plus anciennes sauvegardes qu'elle a faites, quand elle en demande une nouvelle":                                                                                     "Delete for good the oldest backups it made, when it asks for a new one",
	"Supprime ensuite ses plus anciennes. Gardées :":                                                                                                                                                "Then deletes its oldest ones. Kept:",
	"Sauvegarder le serveur":                                                   "Back up the server",
	"Restaurer une sauvegarde":                                                 "Restore a backup",
	"Préparer un téléchargement":                                               "Prepare a download",
	"Le serveur a déjà toutes les sauvegardes que son panel permet.":           "The server already has all the backups its panel allows.",
	"Cette sauvegarde n'existe plus sur le panel, ou n'est pas de ce serveur.": "This backup is no longer on the panel, or is not of this server.",
	"Le serveur est suspendu, ou son panel travaille déjà dessus.":             "The server is suspended, or its panel is already working on it.",
	"Le panel a essayé, puis a échoué. Après une restauration, des fichiers peuvent manquer : regarde le serveur.": "The panel tried, then failed. After a restore, files may be missing: look at the server.",
	"Restauration terminée, mais le panel ne dit pas si elle a réussi : regarde les fichiers du serveur.":          "Restore finished, but the panel does not say whether it worked: look at the files of the server.",
	"Demande acceptée par le panel, mais sa fin n'a pas été vue : regarde-le avant de recommencer.":                "The panel accepted the request, but its end was not seen: look at it before trying again.",
	"Le panel ne dit pas si la restauration a réussi : regarde les fichiers du serveur":                            "The panel does not say whether the restore worked: look at the files of the server",
	"Action demandée par un client":                 "Action asked by a customer",
	"Laisser les clients redémarrer leurs serveurs": "Let the customers restart their servers",
	"Cairn le fait tout de suite, sans attendre l'équipe : une fois toutes les cinq minutes par service, dix fois par heure par client. Chaque titulaire choisit les collaborateurs qui le peuvent aussi.": "Cairn does it at once, without waiting for the team: once every five minutes for a service, ten times an hour for a customer. Each account holder chooses which collaborators may do it too.",
}

var _ = func() bool { maps.Copy(catalogEN, clientActionsEN); return true }()
