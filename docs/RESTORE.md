# Cairn : sauvegarder et restaurer Cairn lui-même

Cette page parle de la copie de Cairn (comptes, réglages, comptabilité, clés). Pour voir les sauvegardes de tes clients, lis [BACKUPS.md](BACKUPS.md).

## Mettre en place

Dans la console, **Réglages › État et sauvegarde › Sauvegarde de Cairn** (administrateurs) :

1. Choisis un mot de passe pour les sauvegardes, 14 caractères au moins, différent de celui de ton compte.
2. Laisse cochée « Sauvegarder tout seul chaque nuit ». L'heure se change dans Tâches automatiques.
3. Clique sur « Sauvegarder maintenant » : la page **Opérations** montre l'avancement. Puis vérifie ton mot de passe avec le formulaire de la page.

**Note ce mot de passe hors du serveur.** Cairn ne le garde pas : sans lui, personne ne peut rouvrir une sauvegarde.

Un échec est envoyé sur tes alertes, comme pour les autres tâches. La page prévient aussi quand rien n'a réussi depuis deux jours.

## Où vont les fichiers

Par défaut dans le dossier `backups`, à côté de celui des extensions : `/var/lib/cairn/backups` si `cairn.json` place les extensions dans
`/var/lib/cairn/extensions`. La variable `CAIRN_SELF_BACKUP_DIR` choisit un autre dossier, par exemple un partage réseau monté. Un dossier par Cairn :
deux Cairn dans le même dossier supprimeraient chacun les fichiers de l'autre.

Une sauvegarde sur le même disque ne protège pas d'une panne de ce disque. Télécharge un fichier de temps en temps, ou place le dossier ailleurs.
Cairn n'envoie pas encore lui-même ses sauvegardes vers un stockage S3 ou un Drive.

Cairn garde les 14 dernières (réglable, de 3 à 365) et ne supprime les anciennes qu'après une sauvegarde réussie.

## Ce qu'il y a dedans

| Dedans | Pas dedans |
|---|---|
| Toute la base : comptes, jetons, réglages, comptabilité, historique, espace client | Les variables d'environnement : adresse de MongoDB, jetons cités par `cairn.json`, mots de passe d'envoi |
| Le dernier inventaire, et un par jour sur un mois | Les autres inventaires |
| Les clés `cairn.key` et `portal.key`, ou la clé tirée de `CAIRN_SECRET_KEY` et `CAIRN_PORTAL_KEY` | Les rapports écrits en fichiers et les journaux |
| `cairn.json`, `finance.json`, `tasks.json`, `mapping.json`, certificats `ca_file` | Le programme `cairn` et la configuration du système |
| Les extensions installées et leurs données | |

Le fichier permet donc d'ouvrir tous les jetons enregistrés dans Cairn : il est chiffré en entier, et son mot de passe compte autant qu'eux.

La base est lue pendant que Cairn tourne, collection par collection. Une écriture faite pendant ces quelques secondes peut être dans l'une et pas dans l'autre.
Pour une copie figée, par exemple avant une mise à jour, arrête Cairn et lance `cairn selfbackup create`.

## Restaurer

1. Installe Cairn, dans la même version ou une plus récente, et MongoDB. Remets les variables d'environnement, au moins `CAIRN_MONGO_URI`.
2. Arrête `cairn web` et `cairn portal`.
3. Lance :

```sh
cairn selfbackup verify  cairn-20270101-033000.cairnbak    # lit tout, ne change rien
cairn selfbackup restore cairn-20270101-033000.cairnbak    # montre ce qui va changer, puis demande
```

- **Windows** : `start.bat restaurer cairn-20270101-033000.cairnbak`
- **systemd** : `sudo systemctl stop cairn cairn-portal`, puis

  ```sh
  sudo systemd-run -p EnvironmentFile=/etc/cairn/cairn.env -p WorkingDirectory=/etc/cairn \
    --pty --wait --collect /usr/local/bin/cairn selfbackup restore -actor "$USER" /chemin/complet/fichier.cairnbak
  ```

  Lancée par root, la commande rend les fichiers au compte de Cairn.
- **Compose** : `docker compose -f deploy/compose.yaml stop cairn portal`, puis
  `docker compose -f deploy/compose.yaml run --rm cairn selfbackup restore -actor "$USER" cairn-20270101-033000.cairnbak`.
  `/etc/cairn` y est en lecture seule : garde la même `CAIRN_SECRET_KEY` qu'avant.

### Ce que Cairn vérifie

- Le fichier entier est relu avant de toucher à quoi que ce soit : un fichier abîmé, coupé ou un mauvais mot de passe arrête tout.
- Il refuse si une console utilise encore la base, si la sauvegarde vient d'un Cairn plus récent, ou si la clé de cette machine n'est pas la bonne.
  Il ne voit pas si `cairn portal` tourne : c'est à toi de l'arrêter.
- Il montre ce que la base contient maintenant et après, et te fait taper le nom de la base.
- Il copie d'abord l'état actuel dans un fichier `…-avant-restauration.cairnbak`, avec le même mot de passe. Pour revenir en arrière, restaure ce fichier.
- Les données sont chargées à côté des actuelles et comptées avant de les remplacer. En cas de coupure pendant le remplacement, Cairn refuse de démarrer :
  relance la même commande, elle termine.

### Après

- Comptes, mots de passe, rôles et jetons sont ceux de la sauvegarde. **Un compte désactivé ou un jeton révoqué depuis est de nouveau actif** : refais-le.
- La suspension des impayés réglée dans la console revient en simulation, pour qu'une copie d'essai ne suspende personne. Réactive-la quand tout est vérifié.
- Les opérations qui attendaient ou tournaient au moment de la sauvegarde sont arrêtées : une vieille copie de serveur ne repart pas toute seule.
  Reprends dans la page **Opérations** celles qui servent encore.
- Un `cairn.json` ou `finance.json` différent n'est jamais écrasé : celui de la sauvegarde est écrit à côté, en `.restaure`. L'ancienne clé et les anciennes
  extensions restent à côté, en `.avant-<date>` : supprime-les quand tout marche.
- Le dossier d'une distribution personnalisée (`CAIRN_DISTRIBUTION`) n'est pas dans la sauvegarde : recopie-le sur une machine neuve.
- L'historique des actions fait depuis la sauvegarde n'est plus que dans la copie d'avant restauration.
- Si tu as lancé `deploy/mongo-console.js`, restaure avec le compte `cairn_restore` : voir [MONGODB.md](MONGODB.md).

## Essayer une restauration, sans rien changer

Une sauvegarde jamais restaurée n'est qu'un espoir. Page **Sauvegarde de Cairn**, le bouton **Essayer maintenant** :

1. fait une nouvelle sauvegarde ;
2. la recharge dans la même base MongoDB, dans des collections à part (`essai_restauration_…`), que rien d'autre ne lit ;
3. la met à jour comme au démarrage, puis relit les comptes, le dernier inventaire, le livre des recettes et les jetons, qui doivent s'ouvrir avec la clé de la sauvegarde ;
4. efface cette copie et garde le résultat et la durée.

Tes données ne changent pas et Cairn continue à marcher. Il faut assez de place pour une deuxième copie de la base. Si la machine s'arrête
pendant l'essai, la copie reste jusqu'à l'essai suivant, qui l'efface.

Pour un essai chaque semaine, active « Essayer une restauration » dans **Tâches automatiques** : un échec envoie une alerte, comme toute tâche.
Aucun mot de passe n'est demandé, parce que la clé d'une sauvegarde est encore en mémoire juste après sa création. Pour essayer un fichier plus ancien, il faut son mot de passe :

```sh
cairn selfbackup test                                     # nouvelle sauvegarde, puis essai
cairn selfbackup test cairn-20270101-033000.cairnbak      # ce fichier, avec son mot de passe
```

L'essai relit les fichiers de la sauvegarde (`cairn.json`, extensions, clés), mais ne les écrit pas. Il ne prouve pas non plus que tu as encore le mot de passe :
vérifie-le de temps en temps avec **Vérifier**, sur la même page.

## Tes objectifs : RPO et RTO

- **Perte acceptée (RPO)** : l'âge maximal de la dernière sauvegarde, 48 heures sans réglage. Au-delà, la page le signale. Pour perdre moins, fais aussi des sauvegardes plus fréquentes.
- **Durée de restauration acceptée (RTO)** : comparée à la durée mesurée au dernier essai. Un essai plus long est signalé comme un échec de la tâche, même si la sauvegarde est bonne.

La durée mesurée compte le chargement et la vérification des données. Ajoute le temps d'installer une machine et d'y copier le fichier.

Ces objectifs ne concernent que Cairn. Pour les serveurs de tes clients, l'âge maximal se règle sur chaque source de sauvegardes : voir [BACKUPS.md](BACKUPS.md).

## Récupérer seulement les fichiers

`cairn selfbackup extract fichier.cairnbak -out dossier` écrit les fichiers et les clés dans un nouveau dossier, sans toucher à Cairn.
Les clés y sont en clair : supprime ce dossier ensuite.

## Dans un script

`-password-stdin` lit le mot de passe sur la première ligne de l'entrée standard. Pour `restore`, la deuxième ligne est le nom de la base.
