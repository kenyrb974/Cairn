# Dépanner Cairn

À lire quand quelque chose ne marche pas. Chaque ligne part de ce que tu vois. Le détail d'un sujet est dans son document, cité au passage.

## Où regarder d'abord

1. **Dans la console** : État de Cairn (`/systeme/etat`). Base, collecte, tâches, alertes, sauvegarde de Cairn, disque et extensions, avec un lien vers la page où agir.
2. **Dans le journal** : `journalctl -u cairn -n 100` avec systemd, `docker compose -f deploy/compose.yaml logs --tail 100 cairn` avec Docker, la fenêtre du programme sous Windows.
   L'espace client a le sien : `cairn-portal`, ou `portal` avec Docker.
3. **De l'extérieur** : `/healthz` répond quand le programme tourne, `/readyz` quand la base répond aussi (503 sinon).
4. **Une source en particulier** : Systèmes connectés, qui montre la dernière lecture réussie et l'erreur de la dernière.

Avant de demander de l'aide, note la version (`cairn version`), le mode d'installation et les lignes du journal. Relis-les : retire les adresses, noms de clients et clés.
Une faille de sécurité ne se décrit jamais dans une issue publique : voir [CONTRIBUTING.md](../CONTRIBUTING.md).

## Cairn ne démarre pas

| Dans le journal | Cause et remède |
|---|---|
| `read config: … (without it, set CAIRN_MONGO_URI)` | Pas de `cairn.json` dans le dossier de lancement. Copie `cairn.example.json`, ou donne au moins `CAIRN_MONGO_URI`. |
| `store: unsupported type ""` | La section `store` de `cairn.json` est incomplète : reprends celle de `cairn.example.json`. |
| `store: environment variable … is empty`<br>`source "…": environment variable … is empty` | `cairn.json` cite une variable qui n'est pas remplie. Avec systemd, elle va dans `/etc/cairn/cairn.env` ; avec Docker, dans `deploy/cairn.env`. |
| `mongo ping: … Authentication failed` | Mot de passe ou base d'authentification (`authSource`) faux. Avec Docker, changer un mot de passe dans `deploy/.env` après le premier démarrage ne change pas celui de la base : voir [MONGODB.md](MONGODB.md). |
| `mongo ping: … server selection error` | MongoDB est arrêté ou injoignable à cette adresse. |
| `this database was written by a newer version of Cairn` | Tu es revenu à une version plus ancienne que la base. Remets la nouvelle, ou restaure la sauvegarde faite avant : [MISE-A-JOUR.md](MISE-A-JOUR.md). |
| `le compte MongoDB n'a pas tous les droits de cette version` | Compte limité par `deploy/mongo-console.js` : relance ce script dans la version installée. |
| `-listen … is reachable from the network: it needs an account` | Aucun compte n'existe : `cairn user add -name ton-nom -roles admin`. |
| `… it needs … (behind a reverse proxy that adds TLS: -tls-proxy …)` | Cairn refuse de servir en clair sur le réseau : mets un [reverse proxy](INSTALL.md#reverse-proxy-et-tls), ou un certificat. |
| `un autre Cairn (…) utilise cette base, ou vient d'être coupé` | Pas une erreur. Après une coupure brutale, les tâches attendent deux minutes au plus. Sinon, un autre Cairn tourne vraiment : [HAUTE-DISPONIBILITE.md](HAUTE-DISPONIBILITE.md). |

**L'espace client** s'arrête avec `the customer portal does not start on the network like this`, suivi de ce qu'il faut retirer : il ne doit tenir ni la clé ni le compte MongoDB de la console.
S'il dit `Authentication failed`, son compte n'existe pas encore : lance `deploy/mongo-portal.js` ([PORTAL.md](PORTAL.md)).
S'il répond 503 avec « espace client fermé » dans le journal, ouvre-le dans la console.

## On ne peut pas se connecter

- **Mot de passe perdu** : `cairn user passwd -name ton-nom` en donne un nouveau, affiché une fois.
- **Téléphone et codes de secours perdus** : un autre administrateur retire la double authentification, ou `cairn user 2fa-off -name ton-nom`.
- **« origine refusée »** en envoyant un formulaire : le proxy ne transmet pas le nom demandé par le navigateur. Garde l'en-tête `Host`, comme dans les exemples d'[INSTALL.md](INSTALL.md#reverse-proxy-et-tls).
- **On revient toujours à la page de connexion** : la console est ouverte en `http://` alors qu'elle tourne avec `-tls-proxy`. Passe par l'adresse en `https://`.

## « La base de données ne répond pas »

Cairn tourne, mais MongoDB ne lui répond pas en 3 secondes. La page se recharge toute seule et disparaît dès que la base revient.
L'espace client affiche « Service indisponible » dans le même cas. Les serveurs des clients n'en dépendent pas.

1. Regarde si MongoDB tourne : `systemctl status mongod`, ou `docker compose -f deploy/compose.yaml ps` avec Docker.
2. Regarde la place libre : un disque plein arrête MongoDB.
3. Avec plusieurs MongoDB, le choix d'une nouvelle principale prend quelques secondes : attends la fin.

## Des données manquent ou sont anciennes

Quand un système ne répond pas, Cairn garde ses dernières données connues et écrit leur date. Les autres systèmes continuent.

| Erreur affichée | À vérifier |
|---|---|
| `HTTP 401` | La clé est fausse, supprimée ou expirée. |
| `HTTP 403` | La clé manque d'un droit, ou une liste d'adresses autorisées bloque le serveur de Cairn. Droits par système : [CONNECTEURS.md](CONNECTEURS.md#droits-des-clés). |
| `no datastore can be read` ou `no storage can be read` | Le jeton Proxmox n'a aucun droit : il ne voit rien, sans erreur de Proxmox. Donne le rôle au jeton **et** à son utilisateur. Droits : [BACKUPS.md](BACKUPS.md). |
| `HTTP 429` | Trop de demandes : allonge l'intervalle de collecte. |
| `decode: invalid character '<'` | L'adresse répond par une page web : mauvaise adresse, ou une protection (Cloudflare, page d'attente) devant l'API. |
| `x509: certificate signed by unknown authority` | Certificat fait par toi, courant avec Proxmox : donne `ca_file`, sans désactiver la vérification. |
| `connection refused`, `i/o timeout`, `no such host` | Le système est arrêté, un pare-feu bloque, ou le nom n'existe pas. Avec Docker, `127.0.0.1` désigne le conteneur de Cairn, pas la machine. |

- **Presque tous les services sont en anomalie « Service actif sans serveur lié »** : ils ne sont pas encore reliés. Regarde d'abord le lien d'un seul, sur sa page.
- **Aucune mesure ni sauvegarde d'un panel** : il faut aussi une clé **client** (`client_token_env`), en plus de la clé d'application.
- **« sauvegardes non lues pour certains serveurs »** : le panel les refuse tant qu'un serveur est suspendu, en installation ou en maintenance.

## Rien n'arrive

- **Alertes** : `cairn alert test` envoie un message sur chaque canal et dit lequel refuse. Coche ensuite les événements voulus ([ALERTES.md](ALERTES.md)).
- **Tâches planifiées** : l'heure est celle de la machine ou du conteneur. Le journal écrit « prochain passage » pour chacune au démarrage.
- **Extension arrêtée** : sa page montre la raison et ses derniers messages. Après cinq pannes en dix minutes, Cairn ne la relance plus : corrige, puis `cairn extensions restart <id>`.

## Après une mise à jour

- **Pages de l'espace client en erreur** : relance `deploy/mongo-portal.js` de la **nouvelle** version. Avec Docker, copie d'abord le script dans le conteneur, sinon c'est l'ancien qui tourne.
- **Il faut revenir en arrière** : [MISE-A-JOUR.md](MISE-A-JOUR.md) donne les commandes pour systemd et pour Docker.
- **Restauration « BLOQUÉ : la variable CAIRN_SECRET_KEY … n'est pas la clé de la sauvegarde »** : remets la clé de l'ancienne installation, ou retire la variable pour que Cairn écrive `cairn.key`.
  Le conteneur Docker est en lecture seule : là, remets la clé.
