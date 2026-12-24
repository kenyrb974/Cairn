package web

import "maps"

// restartEN translates the restart page and its outcomes.
var restartEN = map[string]string{
	"Redémarrer":            "Restart",
	"Redémarrer…":           "Restart…",
	"Redémarrer un serveur": "Restart a server",
	"Retour au serveur":     "Back to the server",
	"Sur le panel, crée une clé API dans ton compte administrateur (API Credentials). Mets-la dans une variable d'environnement, puis donne le nom de cette variable dans": "On the panel, create an API key in your administrator account (API Credentials). Put it in an environment variable, then give the name of that variable in",
	", à la source": ", for the source",
	"Relance ensuite Cairn. Cette clé donne accès à tous les serveurs : ne la partage pas.": "Then restart Cairn. This key gives access to every server: do not share it.",
	"Lu à l'instant sur le panel":                                      "Read from the panel just now",
	"Démarrer le serveur":                                              "Start the server",
	": il est éteint, le redémarrage va donc l'allumer.":               ": it is off, so the restart will turn it on.",
	"Arrêter puis relancer le serveur.":                                "Stop the server, then start it again.",
	"Les joueurs ou visiteurs connectés seront coupés.":                "Connected players or visitors will be cut off.",
	"sur le panel qu'il est bien reparti, pendant une minute au plus.": "on the panel that it is back, for one minute at most.",
	"Retape l'identifiant du serveur :":                                "Type the server's identifier again:",
	"La page peut attendre jusqu'à une minute. L'intention puis le résultat sont inscrits dans l'historique à ton nom.": "The page may wait for up to a minute. The intent, then the result, are written to the history under your name.",

	"Allumé":       "On",
	"En démarrage": "Starting",
	"En arrêt":     "Stopping",
	"Éteint":       "Off",

	"Redémarrage vérifié : le serveur est reparti.":                                  "Restart checked: the server is back.",
	"Ce serveur n'est plus dans l'inventaire.":                                       "This server is no longer in the inventory.",
	"Ce serveur est suspendu : réactive d'abord le service.":                         "This server is suspended: unsuspend the service first.",
	"Cairn n'a pas encore la clé qui permet de redémarrer les serveurs de ce panel.": "Cairn does not have the key to restart this panel's servers yet.",
	"Cairn ne sait pas redémarrer les serveurs de cette source.":                     "Cairn cannot restart the servers of this source.",
	"Redémarrage demandé, mais pas encore visible. Un serveur peut mettre plusieurs minutes à s'arrêter : regarde-le sur le panel avant de recommencer.": "Restart requested, but not visible yet. A server may take several minutes to stop: look at it on the panel before trying again.",
	"Résultat inconnu : le panel n'a pas répondu et le redémarrage n'a pas été vu. Regarde le serveur sur le panel avant de recommencer.":                "Unknown outcome: the panel did not answer and the restart was not seen. Look at the server on the panel before trying again.",
	"Le panel refuse une clé de Cairn : vérifie la clé Application et la clé client de cette source.":                                                    "The panel refuses one of Cairn's keys: check the Application key and the client key of this source.",
	"Le panel ne trouve pas ce serveur : il a été supprimé, ou la clé client n'est pas celle d'un administrateur.":                                       "The panel cannot find this server: it was deleted, or the client key is not an administrator's.",
	"Le panel refuse pour l'instant : serveur suspendu, en installation, en transfert ou en restauration, ou node en maintenance.":                       "The panel refuses for now: server suspended, being installed, transferred or restored, or node under maintenance.",
}

var _ = func() bool { maps.Copy(catalogEN, restartEN); return true }()
