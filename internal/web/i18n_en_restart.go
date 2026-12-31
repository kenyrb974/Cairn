package web

import "maps"

// restartEN translates the restart page and its outcomes.
var restartEN = map[string]string{
	"Redémarrer":            "Restart",
	"Redémarrer…":           "Restart…",
	"Redémarrer un serveur": "Restart a server",
	"Retour au serveur":     "Back to the server",
	"Ajoute la clé client de ce panel dans sa configuration. Cette clé donne accès à tous les serveurs : ne la partage pas.": "Add the client key of this panel in its configuration. This key gives access to every server: do not share it.",
	"Ajouter la clé": "Add the key",
	"Un administrateur de Cairn peut l'ajouter dans Réglages › Configuration › Systèmes.": "A Cairn administrator can add it in Settings › Configuration › Systems.",
	"Clé client, pour mesurer et redémarrer les serveurs (facultatif)":                    "Client key, to measure and restart servers (optional)",
	"Enregistrée. Laisse vide pour la garder":                                             "Saved. Leave empty to keep it",
	"Clé client : crée-la sur le panel, dans ton compte administrateur (API Credentials). Elle donne accès à tous les serveurs. Sans elle, Cairn ne mesure et ne redémarre aucun serveur.": "Client key: create it on the panel, in your administrator account (API Credentials). It gives access to every server. Without it, Cairn neither measures nor restarts any server.",
	"Retirer la clé client": "Remove the client key",
	"La lecture marche, mais le panel refuse la clé client : recopie-la en entier, et vérifie que ce n'est pas la clé Application.":                  "Reading works, but the panel refuses the client key: copy it in full, and check that it is not the Application key.",
	"La lecture marche, mais la clé client n'est pas celle d'un administrateur du panel : elle ne pourrait pas redémarrer les serveurs des clients.": "Reading works, but the client key does not belong to a panel administrator: it could not restart the customers' servers.",
	"Lu à l'instant sur le panel":                        "Read from the panel just now",
	"Démarrer le serveur":                                "Start the server",
	": il est éteint, le redémarrage va donc l'allumer.": ": it is off, so the restart will turn it on.",
	"Arrêter puis relancer le serveur.":                  "Stop the server, then start it again.",
	"Les joueurs ou visiteurs connectés seront coupés.":  "Connected players or visitors will be cut off.",
	"sur le panel": "on the panel",
	"sur Proxmox":  "on Proxmox",
	"qu'il est bien reparti, pendant une minute au plus.":         "that it is back, for one minute at most.",
	"Lu à l'instant sur Proxmox":                                  "Read just now on Proxmox",
	"Demander au système du VPS de s'arrêter, puis le relancer.":  "Ask the system of the VPS to stop, then start it again.",
	"S'il n'obéit pas, Proxmox ne coupe rien et il reste allumé.": "If it does not obey, Proxmox cuts nothing and it stays on.",
	"Retape l'identifiant du serveur :":                           "Type the server's identifier again:",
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
