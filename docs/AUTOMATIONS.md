# Automatisations

Une automatisation dit à Cairn : **quand** il se passe ceci, **à condition que** cela, **alors** écris-moi.
Par exemple : la mémoire d'une machine dépasse 90 % pendant 10 minutes, entre 8 h et 22 h, écris sur Discord.

Tout se règle dans Réglages › Automatisations. Une automatisation **écrit des messages**, peut **ouvrir une procédure** que l'équipe suit,
et peut **enchaîner des étapes** : redémarrer ou sauvegarder un serveur, attendre, vérifier, suspendre un service, lancer un travail d'extension.
Sans étape, elle ne touche ni aux serveurs, ni aux clients, ni à la facturation. Une étape qui agit demande l'accord d'une personne, sauf choix contraire d'un administrateur. La page dessine chaque automatisation en trois blocs : quand, à condition que, alors.

## Mise en route

1. Règle au moins une alerte (Discord, Telegram, ntfy, e-mail ou webhook) dans Réglages › Configuration › Alertes.
2. Dans Réglages › Automatisations, choisis ce que Cairn doit guetter, puis remplis le formulaire.
3. « Essayer sans rien envoyer » montre qui serait concerné et le message qui partirait. Rien n'est envoyé ni enregistré.
4. « Dupliquer » reprend tous les réglages d'une automatisation, et des modèles prêts à adapter évitent de partir de zéro.
5. « Proposées d'après ce que Cairn a vu » part de faits : un serveur redémarré trois fois à la main en 30 jours, des arrêts répétés sans demande ou avec la mémoire pleine, une place, un tunnel ou une machine en défaut en ce moment, une sauvegarde en échec.
   Rien n'est créé sans toi. Une proposition disparaît quand une automatisation surveille la même chose, même en pause. Chacun ne voit que ce que son rôle lui montre.
6. Dans le doute, enregistre-la en « Observer seulement » : Cairn note ce qu'il aurait envoyé, sans écrire à personne.

## Ce que Cairn peut guetter

| Quand | D'où vient l'information |
|---|---|
| Mémoire, processeur, disque ou température d'une machine ; machine qui ne donne plus de mesures | mesures prises toutes les 5 minutes ([PERFORMANCES.md](PERFORMANCES.md)) |
| Mémoire ou processeur d'un serveur de jeu | mesures du panel, toutes les 5 minutes |
| Serveur de client ou machine qui s'arrête souvent sans demande | [arrêts et redémarrages](PERFORMANCES.md#arrêts-et-redémarrages) des dernières 24 heures |
| Machine arrêtée, machine virtuelle arrêtée | dernière lecture de l'hyperviseur |
| Mémoire ou disque vendus proches de la limite, peu de ports libres | dernière lecture du panel |
| Système qui ne répond plus, tunnel coupé | dernière lecture |
| Sauvegarde en échec, serveur créé ou supprimé, service suspendu ou réactivé, anomalie, extension en erreur | différence entre deux lectures |

La mémoire **vendue** est ce que tu as promis à tes clients. La mémoire **utilisée** est ce que la machine occupe vraiment.

Pour les mesures, une « machine » est un hôte, une VM ou un conteneur. Un stockage compte aussi pour le disque. Les serveurs de panel ont leurs propres déclencheurs :
un client qui utilise tout ce qu'il a acheté n'est pas forcément une panne. La mémoire d'une VM non plus, car Proxmox y compte le cache du système.
Les températures du processeur et des disques demandent l'[agent](AGENT.md) : sans lui, la règle n'a rien à regarder, et l'essai le montre.

## Conditions et envoi

- **Durée** : elle se compte entre deux mesures, pas depuis l'enregistrement. Cairn mesure toutes les 5 minutes : une durée plus courte ne prévient pas plus vite, et une mesure manquée ne remet pas le compte à zéro. Une mesure de plus de 15 minutes ne déclenche rien et n'annonce aucun retour à la normale.
- **Autres conditions** : jusqu'à six, toutes demandées ou une seule au choix. Elles portent sur le nom, sur le nombre concerné en même temps, sur une autre mesure de la même machine, ou sur ce qui se passe ailleurs au même moment (un système qui ne répond plus, une machine arrêtée, un tunnel coupé), ou sur l'heure (`22:00-07:00`).
  Cairn les juge au moment de prévenir. Pour un état qui dure, il attend qu'elles soient remplies ; un événement est ignoré si elles ne le sont pas. Une mesure que Cairn n'a pas, ou trop ancienne, ne remplit aucune condition.
- **Machine muette** : sans mesure depuis 15 minutes, puis pendant la durée choisie. Une VM arrêtée exprès en fait partie. Une machine retirée de Proxmox n'est plus suivie dès la lecture suivante.
  Au démarrage, Cairn attend 15 minutes avant de juger. Après 8 jours sans mesure, la machine est oubliée.
- **Heures et jours** : pour un état qui dure, Cairn attend la reprise et prévient si le problème est toujours là. Un événement survenu en dehors est ignoré.
- **Rappel et retour à la normale** : facultatifs, pour les états qui durent.
- **Plusieurs objets** : ce qui est remarqué au même moment part en un seul message.
- **Limite** : 12 messages par heure et par automatisation. Au-delà, l'historique le note et rien ne part.
- **Envoi raté** : jusqu'à 5 essais pendant une heure, uniquement vers les alertes qui n'ont pas reçu le message. Un envoi en attente survit à un redémarrage.

L'historique garde 90 jours : ce que Cairn a vu, qui a reçu le message, et ce qui n'est pas parti.

## Ouvrir une procédure

Dans « Alors », choisis une [procédure](PROCEDURES.md). Quand l'automatisation se déclenche, Cairn ouvre un suivi dans « Procédures » et l'indique dans le message.

- Un seul suivi à la fois par automatisation : tant qu'il n'est pas terminé, Cairn n'en ouvre pas d'autre.
- Un rappel ou un retour à la normale n'ouvre rien, et « Observer seulement » non plus.
- Si la procédure a été supprimée, le message part quand même et la page des automatisations le signale.
- Le suivi nomme ce que l'automatisation surveille : il ne se montre qu'aux rôles qui ouvrent aussi la page concernée.
- L'ouverture par Cairn se lit dans l'historique des automatisations, pas dans l'historique des actions.

## Enchaîner des étapes

Sous « Alors », ajoute jusqu'à huit étapes. Elles se font dans l'ordre, une suite par objet concerné.

| Étape | Ce qu'elle fait |
|---|---|
| Écrire un message | un message de plus, sur les mêmes alertes |
| Attendre | de 1 minute à 24 heures |
| Continuer seulement si le problème est toujours là | attend une nouvelle mesure ; si tout va bien, la suite s'arrête |
| Redémarrer le serveur | comme le bouton de la console, état relu ensuite |
| Sauvegarder le serveur | demande une sauvegarde de plus au panel et attend sa fin, 12 heures au plus. N'en supprime aucune : sans place, l'étape échoue |
| Suspendre, réactiver le service | toujours avec l'accord d'une personne |
| Lancer un travail d'une extension | attend la fin du travail et s'arrête s'il échoue. Sans la case « Attendre la fin », l'étape est finie dès qu'il est lancé |

Une étape agit sur le serveur ou le service concerné quand le déclencheur en désigne un, sinon sur celui que tu choisis.

**Dire à l'extension de quoi il s'agit** : dans les réglages transmis, `{"serveur": "{objet}"}` envoie la référence du serveur, du service ou de la machine concerné.
Un travail déjà en attente avec les mêmes réglages n'est pas ajouté une deuxième fois.

**« Sinon »** : avec au moins une condition, une deuxième liste d'étapes sert quand les conditions ne sont pas remplies.
Cairn choisit la branche une seule fois par problème. Dans ce cas, le message et la procédure de « Alors » ne partent pas.

### L'accord d'une personne

Par défaut, une étape qui agit attend dans « Demandes à approuver ». La personne passe par la page habituelle de l'action, avec ses propres droits
et la confirmation à retaper ; une sauvegarde ou un travail d'extension s'approuve depuis la liste. Un refus, ou sept jours sans réponse, arrête la suite. La même demande ne revient pas avant un jour après un refus.

Un administrateur peut cocher « Sans demander l'accord d'une personne » pour un redémarrage, une sauvegarde ou un travail d'extension. Cairn montre alors
un essai avant d'enregistrer : qui serait concerné maintenant, quelles étapes, et si le panel accepte. Changer les étapes demande un nouvel essai.

### Protection contre les boucles

Ces limites comptent ce que **toutes** les automatisations ont fait sur la même cible.

- Une pause entre deux actions sur la même cible : 60 minutes au départ, jamais moins de 5.
- Trois actions par jour sur la même cible au départ, 20 au plus.
- Les sauvegardes se comptent à part : « sauvegarder, puis redémarrer » s'enchaîne sans pause.
- Dix actions par heure et par automatisation.
- Plus de cinq objets concernés d'un coup : aucune suite n'est lancée, c'est sans doute une panne plus large.
- Trois échecs en un jour : l'automatisation redemande l'accord d'une personne.
- Une seule suite à la fois par automatisation et par objet.
- Une action coupée par un arrêt de Cairn n'est jamais refaite : son résultat est noté « à vérifier » et la suite s'arrête. Une étape en retard de plus d'une heure n'est pas faite.

Modifier ou mettre en pause une automatisation arrête ses suites avant l'étape suivante. Le bouton « Arrêter » en arrête une seule ; une action déjà lancée n'est pas annulée.
Chaque action passe par la même file et les mêmes réservations que la console : pas de redémarrage pendant un transfert du même serveur. Le journal l'inscrit au nom de l'automatisation.
Après la [restauration](RESTORE.md) d'une sauvegarde de Cairn, les automatisations qui agissent sans demander passent en « Observer seulement » et les suites en cours sont arrêtées.

## Qui peut quoi

Permission `automations` : écriture pour les rôles CEO, technicien, `infra` et administrateur. Une automatisation et son historique
ne se montrent qu'à une personne dont le rôle ouvre aussi la page concernée : un technicien ne voit pas une automatisation sur la facturation
s'il n'y a pas accès. On ne peut confier à Cairn qu'une action que son propre rôle permet. Seul un administrateur la laisse se faire sans accord, et réactive une telle automatisation ; les autres peuvent la mettre en pause. Chaque création, modification ou retrait est inscrit au journal.

## Limites connues

- Ce qui arrive et repart pendant que Cairn est arrêté n'est pas remarqué. Un état encore présent au redémarrage l'est.
- L'essai d'un événement compare les inventaires d'un jour à l'autre, sur 7 jours au plus : ce qui a changé puis est revenu le même jour n'y est pas.
- Un seul `cairn web` doit tourner par base, sinon les messages partent en double.
- Les messages sont en français, même si la console est en anglais.
- Cairn prévient déjà tout seul de certains problèmes (voir [ALERTES.md](ALERTES.md)) : une automatisation sur le même sujet s'y ajoute.
- Pas d'étape pour publier une annonce ou transférer un serveur.
- Essayé sur un vrai Pelican jetable : redémarrage sans accord suivi d'un message, serveur bloqué (résultat « à vérifier », suite arrêtée) et pause entre deux actions. Essayé aussi sur un vrai Paymenter relié à ce Pelican : suspension, puis réactivation après une attente, demandées par une suite et approuvées par une personne. Sauvegarde d'un serveur, approuvée ou permise d'avance, puis redémarrage : essayés aussi, avec un serveur sans place et Cairn coupé en pleine sauvegarde. Serveur coupé trois fois sans demande : sauvegarde sans accord, puis message. Travail d'une extension d'essai : réussi, en échec, et repris après une coupure de Cairn.
- Un arrêt compte quand sa cause est connue, quelques minutes après. Un système qui ne donne pas la cause n'en fait compter aucun.
- Une version de Cairn plus ancienne ignore les étapes : elle n'envoie que les messages.
