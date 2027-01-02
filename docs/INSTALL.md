# Installer Cairn sur un serveur

*[English version](INSTALL.en.md)*

Trois façons de faire tourner Cairn, de la plus simple à la plus intégrée :

| Méthode | Pour qui | Fichiers |
|---|---|---|
| **Docker Compose** | un serveur avec Docker, MongoDB inclus | `Dockerfile`, `deploy/compose.yaml` |
| **Binaire Linux + systemd** | un serveur sans Docker, MongoDB déjà installé | `deploy/systemd/cairn.service` |
| **Windows** (`start.bat`) | essai ou usage sur ton poste | voir [CONSOLE.md](CONSOLE.md#lancer-la-console) |

Dans tous les cas, la console n'écoute que sur la machine elle-même : un reverse proxy
(Caddy, nginx, Traefik) ajoute TLS devant elle. Lis la [section sécurité](#sécurité) avant d'ouvrir la console au réseau.

## Avec Docker Compose

Prérequis : Docker 24 ou plus récent avec le plugin Compose.

```sh
git clone https://github.com/kenyrb974/Cairn.git cairn && cd cairn
cp deploy/env.example deploy/.env                # mots de passe MongoDB
cp deploy/cairn.env.example deploy/cairn.env     # jetons d'API des sources
cp cairn.example.json deploy/cairn.json          # garde seulement tes sources
chmod 600 deploy/.env deploy/cairn.env
```

1. Dans `deploy/.env`, mets deux mots de passe longs et différents, par exemple tirés avec `openssl rand -base64 32 | tr -d '/+='`.
   `MONGO_ROOT_PASSWORD` ne sert qu'à l'administration de MongoDB ; Cairn utilise `CAIRN_MONGO_PASSWORD`, limité à la base `cairn`.
2. Dans `deploy/cairn.json`, garde tes sources et tes canaux d'alerte (ou retire la section `alerts`) et laisse la section `store` telle quelle : Compose fournit `CAIRN_MONGO_URI`.
   Tout fichier cité par `cairn.json` ou `cairn.env` (finance.json, certificat Proxmox, clé Google Drive, dossier de sauvegardes) doit être monté
   dans le conteneur : décommente les lignes correspondantes de `deploy/compose.yaml`, chemins vus depuis le conteneur (`/etc/cairn/...`).
3. Dans `deploy/cairn.env`, mets les jetons des sources déclarées (droits minimaux : voir [CONNECTEURS.md](CONNECTEURS.md#droits-des-clés)).
   Pour brancher des systèmes ou lier des comptes Cloudflare depuis la console, ajoute `CAIRN_SECRET_KEY` (tirée avec `openssl rand -base64 32`) : le conteneur est en lecture seule et ne peut pas créer sa clé.
4. Crée le compte administrateur, puis démarre :

```sh
docker compose -f deploy/compose.yaml run --rm cairn user add -name admin -roles admin -actor "$USER"
docker compose -f deploy/compose.yaml up -d
docker compose -f deploy/compose.yaml logs -f cairn
```

Le mot de passe initial s'affiche une seule fois ; change-le dans la console, Mon compte.
La console répond sur `http://127.0.0.1:8080` du serveur : ajoute maintenant le [reverse proxy](#reverse-proxy-et-tls).

L'image publiée est `ghcr.io/kenyrb974/cairn` (étiquettes `latest` et par version, `linux/amd64` et `linux/arm64`).
Sans registre, `docker compose -f deploy/compose.yaml build` la construit depuis les sources.
L'image ne contient que le binaire statique, sur une base distroless, et tourne sans droits root, en lecture seule, sans aucune capacité Linux.

Mettre à jour : `docker compose -f deploy/compose.yaml pull && docker compose -f deploy/compose.yaml up -d`, après une sauvegarde. Détails et retour en arrière : [MISE-A-JOUR.md](MISE-A-JOUR.md).
Pour utiliser les extensions sur une installation plus ancienne, il y a [deux réglages à ajouter](#extensions).
Sauvegarder : dans la console, Réglages › État et sauvegarde › Sauvegarde de Cairn. Il faut un dossier où Cairn peut écrire : garde le volume `cairn-state` et la ligne
`CAIRN_SELF_BACKUP_DIR=/var/lib/cairn/backups` de `deploy/cairn.env`. Tout est dans [RESTORE.md](RESTORE.md).

Les autres commandes passent par le même conteneur, par exemple
`docker compose -f deploy/compose.yaml run --rm cairn drift` ou `... run --rm cairn token create -name grafana -scopes billing,infra -days 365`.

## Avec le binaire Linux et systemd

Prérequis : Linux amd64 ou arm64 avec systemd, et MongoDB 6 ou plus récent (essayé avec 6, 7 et 8) avec un utilisateur dédié :

```js
// dans mongosh, connecté en administrateur
use cairn
db.createUser({ user: "cairn", pwd: passwordPrompt(), roles: [{ role: "readWrite", db: "cairn" }] })
```

Télécharge l'archive de la dernière version sur la [page des releases](https://github.com/kenyrb974/Cairn/releases) et vérifie-la :

```sh
VERSION=v0.1.0   # la version voulue
curl -LO https://github.com/kenyrb974/Cairn/releases/download/$VERSION/cairn_${VERSION}_linux_amd64.tar.gz
curl -LO https://github.com/kenyrb974/Cairn/releases/download/$VERSION/SHA256SUMS
sha256sum --check --ignore-missing SHA256SUMS
tar xzf cairn_${VERSION}_linux_amd64.tar.gz && cd cairn_${VERSION}_linux_amd64
```

La somme dit que le fichier est entier. Pour vérifier aussi qu'il a bien été fabriqué par ce dépôt, avec [GitHub CLI](https://cli.github.com) 2.49 ou plus récent
et un compte GitHub :

```sh
gh attestation verify cairn_${VERSION}_linux_amd64.tar.gz --repo kenyrb974/Cairn
gh attestation verify oci://ghcr.io/kenyrb974/cairn:${VERSION#v} --repo kenyrb974/Cairn   # l'image Docker
```

La liste des composants de chaque binaire (SBOM, format CycloneDX) est le fichier `.cdx.json` du même nom.

Après la v0.2.0-beta.2, tu peux aussi refaire toi-même ces fichiers : le même code donne les mêmes, à l'octet près. Il faut Linux, Git, Go 1.21 ou plus récent
(il télécharge la version exacte), `jq` et `zip`. Ni l'image Docker, ni les versions précédentes ne se comparent ainsi.

```sh
git clone --depth 1 --branch $VERSION https://github.com/kenyrb974/Cairn cairn-$VERSION
cairn-$VERSION/.github/build-release.sh $VERSION
diff SHA256SUMS cairn-$VERSION/dist/SHA256SUMS && echo identique
```

Installe le binaire, un utilisateur système et la configuration :

```sh
sudo install -m 0755 cairn /usr/local/bin/cairn
sudo useradd --system --home-dir /var/lib/cairn --shell /usr/sbin/nologin cairn
sudo install -d -m 0750 -o root -g cairn /etc/cairn
sudo install -m 0640 -o root -g cairn cairn.example.json /etc/cairn/cairn.json
sudo install -m 0640 -o root -g cairn deploy/systemd/cairn.env.example /etc/cairn/cairn.env
sudoedit /etc/cairn/cairn.json /etc/cairn/cairn.env   # tes sources, tes jetons, CAIRN_MONGO_URI
```

Le fichier `/etc/cairn/cairn.env` appartient à root et n'est lisible que par le groupe `cairn` : l'utilisateur du service lit ses jetons sans pouvoir les modifier.
Pour le suivi financier, ajoute `/etc/cairn/finance.json` avec les mêmes droits.
Pour lier des comptes Cloudflare depuis la console, définis `CAIRN_SECRET_KEY` dans `cairn.env` (tirée avec `openssl rand -base64 32`) : le service ne peut pas écrire dans `/etc/cairn`.

Crée le compte administrateur avec l'identité et l'environnement du service, puis active-le :

```sh
sudo systemd-run --uid=cairn --gid=cairn -p EnvironmentFile=/etc/cairn/cairn.env -p WorkingDirectory=/etc/cairn \
  --pty --wait --collect /usr/local/bin/cairn user add -name admin -roles admin -actor "$USER"
sudo install -m 0644 deploy/systemd/cairn.service /etc/systemd/system/cairn.service
sudo systemctl daemon-reload
sudo systemctl enable --now cairn
journalctl -u cairn -f
```

L'unité fournie limite le service au strict nécessaire : système de fichiers en lecture seule, pas d'accès à `/home`,
aucune capacité, appels système restreints, réseau IP seulement. `systemd-analyze security cairn` en donne le détail.

Mettre à jour : `sudo cairn update apply` sauvegarde, remplace le programme, vérifie, et remet l'ancien en cas d'échec ; la commande affichée à la fin revient en arrière. Voir [MISE-A-JOUR.md](MISE-A-JOUR.md).
À la main : remplace `/usr/local/bin/cairn` par le nouveau binaire puis `sudo systemctl restart cairn`.
Pour utiliser les extensions sur une installation plus ancienne, il y a [deux réglages à ajouter](#extensions).
Sauvegarde Cairn avant (`cairn selfbackup create`, Cairn arrêté, voir [RESTORE.md](RESTORE.md)) : elle est mise à jour au démarrage, et les prochaines versions de Cairn refuseront une base plus récente qu'elles.
Revenir en arrière : remets l'ancien binaire **et** la sauvegarde. Une version d'avant la première mise à jour de la base l'ouvre sans avertir,
mais ne lit pas un gros inventaire compressé (plus de 8 Mo) et ne connaît pas les actions au « résultat inconnu ».
Avec l'espace client, remets aussi [les droits MongoDB de l'ancienne version](PORTAL.md#mettre-à-jour-un-espace-client-déjà-installé).

### Depuis la v0.1.0

Rien à convertir : comptes, réglages, comptabilité, mesures, espace client et sauvegardes sont repris tels quels. Dans l'ordre :

1. Sauvegarde Cairn, puis remplace le programme et redémarre **la console en premier** : elle prépare ce que lit l'espace client.
2. Avec l'espace client, relance [`deploy/mongo-portal.js`](../deploy/mongo-portal.js) : il lit de nouvelles collections. Sans cela, il marche mais n'affiche pas les mesures des serveurs, et son journal le dit.
3. Redémarre l'espace client. Ouvert au réseau, il refuse maintenant de démarrer s'il peut atteindre les secrets de la console (compte MongoDB trop large, `CAIRN_SECRET_KEY`,
   `CAIRN_MONGO_URI` ou `cairn.key` lisible) ; son message dit quoi retirer. Voir [PORTAL.md](PORTAL.md).

Ce qu'un client peut faire de nouveau (redémarrer, gérer ses sauvegardes) est éteint au départ. Le retour à la v0.1.0 marche aussi : si un canal d'alerte
a reçu depuis l'événement « Copie de serveur à valider », décoche-le avant. Chaque version est vérifiée sur une sauvegarde faite par la v0.1.0 publiée.

Surveillance : `/healthz` répond quand Cairn tourne, `/readyz` seulement si MongoDB répond aussi (503 sinon).
Pour le reste (lectures, tâches, alertes, sauvegarde, disque) : la page **Réglages › État et sauvegarde › État de Cairn**, ou `GET /api/v1/health?fail=bad` avec un jeton d'API, qui répond 503 quand une partie est en panne.

## Reverse proxy et TLS

Cairn écoute sur `127.0.0.1:8080` ; le reverse proxy reçoit HTTPS et lui transmet les requêtes.
L'option `-tls-proxy` (présente dans l'image Docker et dans l'unité systemd) indique à Cairn que TLS est assuré devant lui :
les cookies de session sont alors marqués `Secure`.

Avec **Caddy**, qui obtient et renouvelle le certificat tout seul :

```
cairn.example.com {
	reverse_proxy 127.0.0.1:8080
}
```

Avec **nginx** (certificat obtenu par exemple avec certbot) :

```nginx
server {
    listen 443 ssl;
    http2 on;
    server_name cairn.example.com;
    ssl_certificate     /etc/letsencrypt/live/cairn.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/cairn.example.com/privkey.pem;
    add_header Strict-Transport-Security "max-age=31536000" always;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;          # obligatoire : les formulaires vérifient l'origine
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;  # adresse du visiteur, pour la limite d'essais
        proxy_read_timeout 200s;              # une action relit les sources deux fois
    }
}
```

Le proxy doit transmettre l'en-tête `Host` d'origine : Cairn refuse un formulaire dont l'origine ne correspond pas.
Pour une console réservée à ton équipe, ajoute une restriction par IP ou un VPN (WireGuard, Tailscale) devant le proxy.

L'espace client (`cairn portal`) se place derrière le même proxy, sous un autre nom et vers `127.0.0.1:8081` : voir [PORTAL.md](PORTAL.md).

### Une seule adresse : espace client à la racine, console sur `/admin`

La console répond aussi sous `/admin`, sans réglage. Le proxy doit lui transmettre le chemin **tel quel**, `/admin` compris.

```
clients.example.com {
	@console path /admin /admin/*
	reverse_proxy @console 127.0.0.1:8080
	reverse_proxy 127.0.0.1:8081
}
```

Avec nginx, dans le bloc `server` ci-dessus, `location /` va vers `127.0.0.1:8081`, et on ajoute avec les mêmes en-têtes et le même délai :

```nginx
    location = /admin  { return 308 /admin/; }
    location /admin/ {
        proxy_pass http://127.0.0.1:8080;     # sans chemin à la fin
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_read_timeout 200s;
    }
```

L'API de la console est alors sous `/admin/api/v1/`, la page de statut sous `/admin/statut`.
**À savoir** : la console devient joignable partout où l'espace client l'est. Limite `/admin` à ton équipe dans le proxy (adresses IP, VPN) et
impose la double authentification (`-require-2fa`). Une adresse à part, privée, reste le choix le plus sûr.

Sans reverse proxy, Cairn peut servir TLS lui-même : `cairn web -listen 0.0.0.0:8443 -tls-cert cert.pem -tls-key key.pem`.

## Connexion de l'équipe par un fournisseur externe

Facultatif. OpenID Connect uniquement : Discord et GitHub, qui n'ont que OAuth2, ne sont pas pris en charge pour l'équipe.

1. Dans **Réglages > Configuration > Connexion de l'équipe**, enregistre l'adresse que ton équipe tape pour ouvrir Cairn.
2. Chez le fournisseur, crée une application web avec l'adresse de retour `https://cairn.example.com/connexion/externe/NOM/retour`.
3. Ajoute le fournisseur dans Cairn avec le même NOM, son adresse exacte (« issuer »), l'identifiant et le secret. Cairn vérifie l'adresse, pas encore le secret.
4. Chacun se connecte avec son mot de passe, puis lie sa connexion externe dans **Mon compte**. Commence par ton compte : c'est l'essai du secret.

Le serveur Cairn doit pouvoir joindre le fournisseur ; le fournisseur n'a pas besoin de joindre Cairn, sauf pour la déconnexion ci-dessous. Ton reverse proxy doit transmettre l'en-tête `Host` d'origine.

- **Panne ou mauvais réglage** : le mot de passe marche toujours. Mot de passe perdu : `cairn user passwd -name NOM` sur le serveur.
- **Déconnexion, facultative** : si le fournisseur sait prévenir les applications (« back-channel logout »), donne-lui `https://cairn.example.com/connexion/externe/NOM/deconnexion`. Se déconnecter chez lui ferme alors les sessions qu'il avait ouvertes dans Cairn. C'est le seul cas où le serveur du fournisseur doit joindre Cairn.
- **Départ** : désactive le compte dans Cairn. Le retirer chez le fournisseur ne suffit pas, son mot de passe Cairn resterait valable et sa session ouverte continuerait.
- **Secret à renouveler** : retire le fournisseur puis ajoute-le avec la même adresse. Les comptes restent liés, les sessions qu'il avait ouvertes sont fermées.

## Tâches planifiées et alertes

Le plus simple : règle les tâches dans la console, Réglages › Configuration. Rien à monter ni à redémarrer.

Sinon, les tâches (`tasks.json`, voir [CONSOLE.md](CONSOLE.md#tâches-planifiées-et-suspension-des-impayés)) tournent à côté de la console avec `-tasks`.
Elles écrivent leurs rapports dans `reports_dir`, qui doit être accessible en écriture alors que le reste ne l'est pas :

- **Compose** : `cp tasks.example.json deploy/tasks.json`, mets `"reports_dir": "/reports"`, puis
  `mkdir deploy/reports && sudo chown 65532:65532 deploy/reports` (l'utilisateur du conteneur), et décommente les deux volumes et la ligne `command` de `deploy/compose.yaml`.
- **systemd** : copie `tasks.example.json` en `/etc/cairn/tasks.json` (mêmes droits que `cairn.json`), mets `"reports_dir": "/var/lib/cairn/reports"`,
  et ajoute `-tasks /etc/cairn/tasks.json` à `ExecStart` avec `sudo systemctl edit --full cairn`.

`-refresh` et la tâche `inventory` font la même chose : garde l'un des deux. La suspension des impayés reste en simulation tant que `mode` n'est pas `apply`.
Les secrets des [alertes](ALERTES.md) vont dans le même fichier que les jetons des sources ; vérifie les canaux avec `cairn alert test`.

## Extensions

Les [extensions](EXTENSIONS.md) ont besoin d'un dossier où Cairn peut écrire, que lui seul modifie. Ajoute à `cairn.json` :

```json
"extensions": { "dir": "/var/lib/cairn/extensions" }
```

- **Compose** : le volume `cairn-state` de `deploy/compose.yaml` est monté à cet endroit.
- **systemd** : l'unité fournie crée `/var/lib/cairn`. Une extension écrite pour Node.js demande de retirer `MemoryDenyWriteExecute=yes` ; les autres non.
- Les réglages secrets des extensions sont chiffrés avec `CAIRN_SECRET_KEY` : définis-la dans les deux cas.
- Lance les commandes `cairn extensions` avec le compte et l'environnement du service (`systemd-run` comme plus haut, ou `docker compose ... run --rm cairn extensions list`).

**Installation faite avant l'arrivée des extensions** : remplacer le binaire ne suffit pas, sinon une installation d'extension échoue avec « read-only file system » ou l'isolation est refusée. Fais aussi ceci :

- **systemd** : ajoute la ligne `"extensions"` ci-dessus à `/etc/cairn/cairn.json`, puis reprends `deploy/systemd/cairn.service` (`sudo install -m 0644 ...` comme plus haut). Si tu as modifié ton unité, garde-la et remets au moins ces deux lignes de l'unité fournie : `StateDirectory=cairn` et `SystemCallFilter=...`, qui autorise Landlock et seccomp. Ensuite : `sudo systemctl daemon-reload && sudo systemctl restart cairn`.
- **Compose** : ajoute la ligne `"extensions"` à `deploy/cairn.json` et reprends de `deploy/compose.yaml` le volume `cairn-state`, à ses deux endroits, puis relance `up -d`.

Il faut Linux 5.13 ou plus récent avec Landlock actif (`cat /sys/kernel/security/lsm`), et Cairn ne doit pas tourner en root : sinon il refuse de lancer une extension.

## Ton nom, ton logo, tes extensions

La variable `CAIRN_DISTRIBUTION` donne le dossier d'une [distribution personnalisée](DISTRIBUTION.md). Mets-la aussi dans
l'environnement de l'espace client. Pour le nom, le logo et la couleur seuls, la page Apparence de la console suffit.

## Langue

La console est en français par défaut. `cairn web -lang en` la met en anglais par défaut ; chacun peut changer
de langue avec le lien en bas du menu (le choix est gardé dans un cookie du navigateur).

## Sécurité

Ce que Cairn fait de lui-même :

- **Pas d'exposition par accident** : `cairn web` refuse d'écouter sur une adresse réseau sans TLS (ou `-tls-proxy`) et sans au moins un compte.
  Tant qu'aucun compte n'existe, la console est en lecture seule et réservée à la machine locale.
- **Comptes et rôles** : chaque compte n'ouvre que ce que son rôle permet (`ceo`, `accountant`, `staff`, `tech`, `admin`, ou `billing`, `infra`, `network`). Mots de passe de 12 caractères au moins,
  hachés (PBKDF2-SHA256) ; double authentification par compte, obligatoire pour tous avec `-require-2fa` ; 5 essais de connexion puis un toutes les 12 s ; sessions fermées après 2 h d'inactivité, au changement de mot de passe et à la désactivation.
- **Formulaires** : jeton CSRF, vérification de l'origine, cookies `HttpOnly` et `SameSite=Strict`.
- **Navigateur** : un seul script, servi par Cairn, sur les pages des comptes connectés ; aucun sur la connexion ni la page de statut ; politique CSP stricte, pas d'affichage dans un cadre.
- **API** : un jeton par outil, limité à ses droits, avec date d'expiration ; seule l'empreinte SHA-256 est stockée ; 10 requêtes par seconde.
- **Actions** : plan affiché, identifiant à retaper, entrée au journal avant et après chaque écriture ; rien n'est fait si MongoDB est injoignable.

Ce qui reste à ta charge :

1. **Secrets** : les jetons ne vont que dans `deploy/cairn.env` ou `/etc/cairn/cairn.env` (droits `0600` ou `0640` root:cairn), jamais dans `cairn.json` ni dans git.
   Donne à chaque source les [droits minimaux](CONNECTEURS.md#droits-des-clés) ; une clé en lecture seule suffit tant que tu n'utilises pas les actions.
2. **TLS partout** : console derrière HTTPS, et `ca_file` pour un Proxmox auto-signé. Cairn ne désactive jamais la vérification des certificats.
3. **MongoDB** : utilisateur dédié limité à `readWrite` sur `cairn`, port non publié (Compose ne l'expose pas ; en natif, `bindIp: 127.0.0.1`), authentification activée.
   [MONGODB.md](MONGODB.md) va plus loin : chiffrement, et historique que même Cairn ne peut pas réécrire.
4. **Accès** : un compte par personne, avec le rôle le plus étroit ; désactive les comptes des départs (ils restent dans le journal).
   Révoque un jeton d'API dès qu'un outil ne s'en sert plus ; préfère une durée de validité courte.
5. **Réseau** : réserve la console à ton équipe (VPN ou liste d'IP sur le proxy) ; le serveur Cairn doit pouvoir joindre les API des sources, rien de plus.
6. **Sauvegardes** : règle la [sauvegarde de Cairn](RESTORE.md), garde son mot de passe et une copie hors du serveur, et essaie une restauration de temps en temps.
   Elle contient la base et les clés, mais pas `cairn.env` : garde-le à part.
   `cairn finance verify` contrôle que le livre n'a été ni modifié ni amputé.
7. **Mises à jour** : suis les [releases](https://github.com/kenyrb974/Cairn/releases) et vérifie les sommes `SHA256SUMS` avant d'installer.

Avec `-tls-proxy`, l'adresse du visiteur (limite d'essais de connexion, journal) est la **dernière** de l'en-tête `X-Forwarded-For`,
celle que ton proxy ajoute lui-même. Caddy et Traefik l'envoient d'office ; nginx a besoin de la ligne `proxy_set_header X-Forwarded-For` ci-dessus.
Sans cet en-tête, tous les visiteurs partagent la même limite. Derrière deux proxys à la suite, c'est l'adresse du premier proxy qui compte.
Tant qu'aucun compte n'existe, la console ne se lit que depuis la machine de Cairn, jamais à travers un proxy.

**Arrêt** : `systemctl stop` et `docker compose stop` laissent finir l'action en cours (60 s au plus) et notent son résultat au journal.

Une faille ? Écris au mainteneur par un canal privé (avis de sécurité GitHub du dépôt) plutôt qu'en issue publique.
