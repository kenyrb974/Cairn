# Mettre à jour Cairn, et revenir en arrière

Avec systemd, une commande fait tout : sauvegarde, remplacement du programme, vérification, et retour à l'ancienne version si la nouvelle ne marche pas.
Avec Docker Compose, il y a quatre lignes à lancer.

## Avant la première fois

Choisis le mot de passe des sauvegardes dans la console, page **Sauvegarde de Cairn**, et garde-le hors du serveur : sans lui, une sauvegarde ne s'ouvre pas.
Sans mot de passe choisi, la mise à jour s'arrête avant de changer quoi que ce soit.
La console en service doit aussi répondre : sinon, la commande ne pourrait pas vérifier la nouvelle version, et refuse avant de rien arrêter.

## Avec systemd

```sh
cairn update check              # quelle est la dernière version ? Ne change rien
sudo cairn update apply         # la dernière version stable
sudo cairn update apply -version v0.3.0-beta.1     # une version précise, bêta comprise
```

La commande :

1. télécharge l'archive sur GitHub, vérifie son empreinte SHA-256 et la version du programme ;
2. montre la version en service, la nouvelle, et demande de taper cette dernière ;
3. arrête l'espace client puis la console, et fait une sauvegarde ;
4. garde l'ancien programme dans `/var/lib/cairn-update` et met le nouveau en place ;
5. démarre la console, attend que `/readyz` réponde trois fois de suite, puis démarre l'espace client.

Si un service ne tient pas, elle affiche la fin de ses journaux et remet l'ancienne version. Fermer le terminal pendant l'opération ne l'interrompt pas.
Compte quelques secondes d'arrêt sur une petite base, plus le temps de la sauvegarde sur une grande.

**Une version trop ancienne pour connaître `cairn update`** (v0.1.0) : lance la commande avec le programme de la nouvelle archive.

```sh
tar xzf cairn_v0.2.0_linux_amd64.tar.gz
sudo ./cairn_v0.2.0_linux_amd64/cairn update apply -archive cairn_v0.2.0_linux_amd64.tar.gz -sha256 <empreinte, dans SHA256SUMS>
```

`-archive` sert aussi à un serveur sans accès à GitHub.

**Compare aussi les fichiers de déploiement.** La commande ne touche ni à tes unités systemd, ni à tes réglages, ni aux comptes MongoDB. Ceux de chaque version installée sont dans
`/var/lib/cairn-update/deploy/<version>`.

**Les droits MongoDB se donnent dans cet ordre.** La commande dit quel script relancer, et où il est, sauf s'il n'a pas changé :

1. `mongo-console.js` **avant** de confirmer, si le compte de la console est étroit ([MONGODB.md](MONGODB.md)) ;
2. la mise à jour ;
3. `mongo-portal.js` **après**, avec l'espace client. Relancé trop tôt, il donne des droits que l'ancien espace client peut refuser : il ne redémarrerait pas si la mise à jour échouait.
   Tant qu'il n'est pas relancé, l'espace client marche, et son journal dit quels droits lui manquent.

D'autres noms de services : `-service` et `-portal-service`.

### Revenir en arrière

```sh
sudo /var/lib/cairn-update/cairn update rollback          # l'ancien programme, avec les données d'aujourd'hui
sudo /var/lib/cairn-update/cairn update rollback -data    # l'ancien programme et la sauvegarde d'avant la mise à jour
```

`/var/lib/cairn-update/cairn` est une copie du programme qui a fait la mise à jour : celui en service peut être trop ancien pour connaître cette commande.

- Si tu as relancé `mongo-portal.js` depuis la mise à jour, relance d'abord celui de la version que tu remets. La commande dit où il est, ou de le prendre dans l'archive de cette version.
- Sans `-data`, rien de ce qui a été fait depuis n'est perdu. Si la nouvelle version a transformé la base au point que l'ancienne ne sait plus la lire, la sauvegarde
  d'avant est restaurée, et son mot de passe demandé.
- Avec `-data`, ce qui a été fait depuis la mise à jour est perdu, sauf dans la copie que la restauration fait d'abord ([RESTORE.md](RESTORE.md)).
- Une seule mise à jour peut être annulée : la dernière.
- Avec le compte MongoDB étroit, restaurer demande `cairn_restore`. Mets `CAIRN_MONGO_URI=...` de ce compte dans un fichier que seul root lit, puis ajoute
  `-restore-env /root/cairn-restore.env`. Supprime ce fichier ensuite.

Si la restauration échoue (mauvais mot de passe, par exemple), Cairn reste arrêté plutôt que de tourner sur des données qu'il ne sait pas lire. Corrige, puis relance la commande affichée, avec `-data`.

## Avec Docker Compose

Fixe la version **en service** dans `deploy/.env` au lieu de suivre `latest`, pour savoir à laquelle revenir : `CAIRN_TAG=0.1.0`, par exemple.
Le `compose.yaml` de la v0.1.0 ne lit pas `CAIRN_TAG` : reprends d'abord le dossier `deploy` de la nouvelle version, sans toucher à `.env`, `cairn.env` ni `cairn.json`. Puis :

```sh
docker compose -f deploy/compose.yaml stop cairn        # et portal, si tu as l'espace client
docker compose -f deploy/compose.yaml run --rm -T cairn selfbackup create -actor "$USER"
# mets la nouvelle version dans CAIRN_TAG, puis :
docker compose -f deploy/compose.yaml pull && docker compose -f deploy/compose.yaml up -d
docker compose -f deploy/compose.yaml logs --tail 20 cairn
```

Avec l'espace client, relance ensuite `mongo-portal.js`, puis l'espace client :

```sh
docker compose -f deploy/compose.yaml cp deploy/mongo-portal.js mongo:/tmp/mongo-portal.js
docker compose -f deploy/compose.yaml exec mongo sh -c 'mongosh "mongodb://root:$MONGO_INITDB_ROOT_PASSWORD@localhost/admin" /tmp/mongo-portal.js'
docker compose -f deploy/compose.yaml --profile portal pull portal
docker compose -f deploy/compose.yaml --profile portal up -d
```

La ligne `cp` est nécessaire : le conteneur MongoDB déjà lancé garde l'ancien script quand le fichier est remplacé, et rien ne le signale.
Avec un compte MongoDB étroit, relance de la même façon `mongo-console.js`, mais **avant** de démarrer la nouvelle version.

Pour revenir en arrière, remets l'ancienne valeur de `CAIRN_TAG` et relance `up -d`. Si le journal dit que la base vient d'une version plus récente, restaure la sauvegarde
avec l'ancienne version, Cairn arrêté : `docker compose -f deploy/compose.yaml run --rm cairn selfbackup restore <fichier>`.

## Deux Cairn sur une base

Mets à jour celui de secours, puis l'autre : voir [HAUTE-DISPONIBILITE.md](HAUTE-DISPONIBILITE.md). Quand la nouvelle version transforme la base, l'ancien ne peut plus
redémarrer dessus : ne laisse pas passer de temps entre les deux.

## Limites

- Sur une bêta, `update check` annonce aussi les bêtas suivantes. `apply` n'en installe une que si tu la nommes avec `-version`.
- Sur un programme qui n'est pas une version publiée (fabriqué depuis le code), `update check` ne sait pas dire si la dernière version est plus récente, et `apply` demande `-version`.
- L'empreinte dit que l'archive est celle que GitHub publie. Pour vérifier qui l'a fabriquée, lance `gh attestation verify` ([INSTALL.md](INSTALL.md)).
- Cairn ne se met jamais à jour seul et n'interroge pas GitHub de lui-même : la commande est lancée par une personne.
- Le service n'a pas le droit de changer son programme : c'est voulu, un défaut de Cairn ne peut donc pas en installer un autre.
- Sous Windows, il n'y a pas de commande : sauvegarde, remplace le programme, relance.
- Essayé sur une machine jetable (Ubuntu 24.04, MongoDB 8) : depuis la v0.1.0 publiée, avec une version qui s'arrête au démarrage, une autre qui transforme la base puis s'arrête,
  un mauvais mot de passe, avec l'espace client, un compte MongoDB étroit et une adresse d'écoute prise dans une variable.
- Docker Compose : essayé de la v0.1.0 à la v0.2.0-beta.1 puis retour, sauvegarde comprise, sur une petite base inventée et avec des images fabriquées sur place.
  De la v0.2.0-beta.1 au code du 31/12/2026, avec l'espace client : mise à jour, retour par `CAIRN_TAG`, puis base marquée plus récente, refus de l'ancienne version et restauration de la sauvegarde.
  Avec les images publiées, téléchargées par `pull` : de la v0.2.0-beta.1 à la v0.2.0-beta.2, puis retour, sur une base presque vide.
