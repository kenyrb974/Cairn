package web

import "maps"

// exportsEN translates the export of a server.
var exportsEN = map[string]string{
	"Exporter un serveur":                    "Export a server",
	"Export d'un serveur":                    "Export of a server",
	"Archives exportées":                     "Exported archives",
	"Exporter ses fichiers…":                 "Export its files…",
	"En préparation":                         "Being made",
	"Prête":                                  "Ready",
	"Supprimée":                              "Deleted",
	"Supprimée le":                           "Deleted on",
	"Supprimée par":                          "Deleted by",
	"Taille, une fois dépaquetée":            "Size once unpacked",
	"Bases de données à exporter toi-même :": "Databases to export yourself:",
	"Télécharger l'archive":                  "Download the archive",
	"Supprimer l'archive":                    "Delete the archive",
	"Faire l'archive":                        "Make the archive",
	"L'archive n'est pas chiffrée et peut contenir des mots de passe, dans les fichiers de réglage du jeu : ne la donne qu'au client à qui est ce serveur.": "The archive is not encrypted and may hold passwords, in the settings files of the game: only give it to the customer who owns this server.",
	"Elle occupe la place d'une sauvegarde de ce serveur sur le panel. Supprime-la une fois téléchargée.":                                                   "It takes the place of one backup of this server on the panel. Delete it once downloaded.",
	"Fermer cet export même si le panel ne répond pas ou si le serveur n'existe plus":                                                                       "Close this export even if the panel does not answer or the server no longer exists",
	"Le serveur":               "The server",
	"Exporter les fichiers de": "Export the files of",
	"Une archive":              "An archive",
	"de tous les fichiers, faite et gardée par le panel.": "of all the files, made and kept by the panel.",
	"La relecture": "A reading",
	"de toute l'archive, pour savoir qu'elle est bonne.": "of the whole archive, to know that it is good.",
	"Le téléchargement":                                  "The download",
	"par toi, autant de fois qu'il faut.":                "by you, as many times as needed.",
	"La suppression":                                     "The deletion",
	"de l'archive, quand tu la demandes.":                "of the archive, when you ask for it.",
	"Rien n'est modifié ni supprimé sur le serveur. Les bases de données et les réglages du panel ne sont pas dans l'archive.": "Nothing is changed or deleted on the server. The databases and the settings of the panel are not in the archive.",
	"Le serveur tourne : ce qui change pendant l'archive peut manquer. Arrête-le d'abord sur son panel pour une copie exacte.": "The server is running: what changes while the archive is made may be missing. Stop it first in its panel for an exact copy.",
	"Faire l'archive sur le panel":                                           "Make the archive on the panel",
	"Relire toute l'archive (Mo)":                                            "Read the whole archive back (MB)",
	"Il manque la clé client de ce panel : ajoute-la dans sa configuration.": "The client key of this panel is missing: add it to its configuration.",
	"Choisis un serveur.":                                                    "Choose a server.",
	"Ce serveur a déjà une archive : supprime-la d'abord.":                   "This server already has an archive: delete it first.",
	"Archive supprimée du panel. Le serveur n'a pas été touché.":             "Archive deleted from the panel. The server was not touched.",
	"Cet export a changé entre-temps : voici où il en est.":                  "This export has changed in the meantime: here is its state.",
	"L'archive n'a pas été supprimée.":                                       "The archive was not deleted.",
}

var _ = func() bool { maps.Copy(catalogEN, exportsEN); return true }()
