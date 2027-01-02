# Utiliser la console, la ligne de commande et l'API

Installer Cairn sur un serveur : [INSTALL.md](INSTALL.md). Relier un système et créer sa clé : [CONNECTEURS.md](CONNECTEURS.md#droits-des-clés).

## Configurer depuis la console

Cairn n'a besoin que de l'adresse de sa base MongoDB (`CAIRN_MONGO_URI`). Tout le reste se règle dans la console, avec un compte
administrateur : **Réglages › Configuration**.

```sh
export CAIRN_MONGO_URI=mongodb://cairn:...@localhost:27017/cairn
go run ./cmd/cairn user add -name admin -roles admin   # mot de passe affiché une fois
go run ./cmd/cairn web                                 # http://127.0.0.1:8080
```

- **Systèmes** : tous ceux de [CONNECTEURS.md](CONNECTEURS.md). Chaque connexion est testée avant d'être enregistrée.
  Aucun n'est obligatoire : sans système branché, la comptabilité, les échéances, la page de statut, les annonces et l'équipe fonctionnent.
- **Tâches automatiques** : Cairn relit les systèmes toutes les 15 minutes, et fait seul les rapports et rappels que tu actives. Après un arrêt, une tâche
  manquée est rattrapée une fois. La suspension des impayés reste en simulation tant qu'un administrateur ne confirme pas le contraire.
- **Alertes** et **Finances** : ce que contenaient la section `alerts` de `cairn.json` et `finance.json`.
- **Saisie à la main** : les boutons « Ajouter » des pages Clients, Services et Machines enregistrent un client, un service ou un VPS (fournisseur, adresse,
  coût, client, renouvellement, emplacement des sauvegardes) sans système branché. Ces fiches portent la mention « Saisi à la main » et ne sont jamais
  suspendues par Cairn. Aucun mot de passe ni clé SSH n'est demandé.

**Console ou fichiers ?** Ce qui est réglé dans la console gagne ; les fichiers valent pour le reste et ne sont jamais modifiés. Un bouton reprend
tout ce qui vient des fichiers. Ensuite, réduis `cairn.json` à sa section `store`, ou retire-le si `CAIRN_MONGO_URI` suffit : tant qu'il liste
des sources, leurs variables d'environnement restent obligatoires au démarrage. Un dossier de sauvegardes (`dir`)
ne se choisit dans la console que parmi ceux autorisés par `CAIRN_BACKUP_DIRS` (voir [BACKUPS.md](BACKUPS.md)).

Les secrets sont chiffrés avant d'être enregistrés et ne sont plus jamais affichés. La [sauvegarde de Cairn](RESTORE.md) contient aussi leur clé (`cairn.key` ou `CAIRN_SECRET_KEY`).

## Lancer la console

Sous Windows, double-clique sur `start.bat` : il compile Cairn, charge tes jetons depuis `cairn.env.bat`
(modèle : `cairn.env.example.bat`, ignoré par git), lance la console et ouvre le navigateur.
Au premier lancement il crée `cairn.env.bat` : mets-y l'adresse MongoDB, le reste se règle dans la console.
`start.bat compte` crée ton compte administrateur. `start.bat demo` montre la console avec des données
et des systèmes fictifs (comptes `demo`, `ceo`, `comptable`, `staff` et `technicien`, mot de passe `demo-cairn-2026` : un par rôle) : tu peux y tester les actions sans risque.

```sh
go run ./cmd/cairn user add -name admin -roles admin        # mot de passe initial tiré au hasard, affiché une fois
go run ./cmd/cairn user add -name compta -roles accountant
go run ./cmd/cairn user list
go run ./cmd/cairn user roles -name compta -roles staff      # change le rôle, effet immédiat
go run ./cmd/cairn user passwd -name compta                # nouveau mot de passe, affiché une fois
go run ./cmd/cairn user disable -name compta               # désactivé, jamais supprimé (le journal garde qui a fait quoi)
go run ./cmd/cairn user 2fa-off -name compta               # retire la double authentification (téléphone perdu)
go run ./cmd/cairn web -refresh 15m -finance finance.json  # http://127.0.0.1:8080
```

Tant qu'aucun compte n'existe, la console est en lecture seule et n'écoute que sur cette machine.
Pour l'ouvrir au réseau, il faut TLS et au moins un compte, sinon `cairn web` refuse de démarrer :

```sh
go run ./cmd/cairn web -listen 0.0.0.0:8443 -tls-cert cert.pem -tls-key key.pem
```

Derrière un reverse proxy qui ajoute TLS, garde `-listen 127.0.0.1:8080` et ajoute `-tls-proxy`.
La console est en français par défaut ; `-lang en` la met en anglais, et chacun peut changer avec le lien en bas du menu.
Sur un téléphone, le menu s'ouvre avec le bouton « Menu » et chaque ligne d'un tableau devient une fiche. Pour installer la console
sur l'écran d'accueil : « Sur l'écran d'accueil » dans le menu Partager de Safari, « Installer l'application » dans celui de Chrome. Il faut
une adresse en HTTPS et une connexion Internet : rien n'est gardé sur le téléphone.
Les anciennes adresses (`/clients`, `/finance`…) redirigent vers les nouvelles.
Console de démonstration sans `start.bat` : `CAIRN_WEB_DEMO=127.0.0.1:8099 go test ./internal/web -run TestDemoServe -timeout 0`.

## Comptes et rôles

Chaque compte a un rôle, et ne voit dans le menu que ce qui le concerne. Le menu a une ligne par sujet ; les pages d'un même sujet sont des onglets en haut de la page, et **Rechercher** dit à quoi sert chacune. Le serveur vérifie les mêmes droits sur chaque page et chaque action :

| Partie de la console | CEO (`ceo`) | Comptable (`accountant`) | Staff (`staff`) | Technicien (`tech`) |
|---|---|---|---|---|
| Anomalies | voir | | voir | voir |
| Clients et services | voir, suspendre, réactiver | voir | voir, suspendre, réactiver | |
| Comptabilité et chiffres | voir, écritures, import | voir, écritures, import | | |
| Serveurs, machines, sauvegardes | voir | | voir | voir, actualiser, agir sur le panel |
| Domaines et réseau | voir | | voir | voir et agir |
| Page de statut, annonces et incidents | voir, publier | | voir, publier | voir, publier |
| Disponibilité promise (SLA) | voir, modifier | | voir | voir |
| Tickets de support | voir, rattacher | | voir, rattacher | |
| Procédures | voir, écrire, suivre | | voir, écrire, suivre | voir, écrire, suivre |
| Automatisations | voir, écrire | | | voir, écrire |
| Recherche dans les logs | | | | voir |
| Extensions installées | voir | | | |
| Historique des actions | voir | | | |
| Systèmes connectés | voir | | | voir |
| Équipe et rôles | voir | | | |
| Explications par l'IA | demander | | demander | demander |
| Jetons d'API | | | | |
| Configuration | | | | |

La recherche et la page Changements sont ouvertes à tous les comptes, mais ne montrent que ce que le rôle peut voir.
Les échéances, les impayés, les règlements et la banque suivent la comptabilité ; la place restante et les clients touchés
par une panne suivent les serveurs ; les comptes Cloudflare suivent le réseau.

`admin` fait tout, y compris créer les comptes, changer les rôles, gérer les jetons d'API et configurer Cairn. Les montants (paiements, coût des
machines) ne s'affichent qu'aux rôles qui ont la comptabilité. Un compte peut avoir plusieurs rôles : les droits s'additionnent.
Les anciens rôles restent valables : `billing` (clients, services et comptabilité), `infra` (serveurs, page de statut) et
`network` (réseau), chacun avec les anomalies.

Chaque action relit les sources, montre le plan, demande de retaper
l'identifiant concerné, puis s'inscrit au journal (intention avant, résultat après, au nom du compte).
Les formulaires sont protégés (jeton CSRF, même origine), les sessions expirent après 2 h d'inactivité
et se ferment quand le mot de passe change ou que le compte est désactivé.
Rendu côté serveur, une feuille de style (thèmes clair et sombre selon le système, polices embarquées), et un seul petit script, sans dépendance, pour les suggestions de la recherche (la console fonctionne sans lui).

**Double authentification.** Chaque compte peut l'activer dans Mon compte : Cairn affiche un QR code
à scanner avec une application d'authentification (Aegis, 2FAS, Google Authenticator, Bitwarden…),
puis la connexion demande, après le mot de passe, le code à 6 chiffres. Dix codes de secours à usage
unique s'affichent une seule fois à l'activation (seule leur empreinte est gardée). Un code n'est jamais
accepté deux fois, et cinq codes faux renvoient au mot de passe. Activer ou retirer la double
authentification ferme les autres sessions du compte. Téléphone perdu : un autre administrateur la retire
dans Réglages › Équipe et rôles, ou `cairn user 2fa-off` sur le serveur. Avec `cairn web -require-2fa`, un compte
sans double authentification ne voit que la page qui l'active.

**Connexion externe.** L'équipe peut se connecter par un fournisseur OpenID Connect (Google, Microsoft, Keycloak, Authentik…), à ajouter dans
Réglages › Configuration › Connexion de l'équipe. Il remplace seulement le mot de passe d'un compte qui existe déjà et que son titulaire a lié
dans Mon compte : il ne crée aucun compte, ne donne aucun rôle et ne dispense pas du code à 6 chiffres. Le mot de passe marche toujours,
même si le fournisseur est en panne. Mise en route : [INSTALL.md](INSTALL.md#connexion-de-léquipe-par-un-fournisseur-externe).

## Ce que montrent les pages

**Recherche.** Dès deux caractères, le champ en haut de chaque page propose les clients, services, serveurs, machines (physiques et virtuelles) et
domaines qui correspondent, y compris par adresse IP. Flèches pour choisir, Entrée pour ouvrir, Échap pour fermer. Chacun ne voit que ce que son rôle peut ouvrir.

**Redémarrer un serveur.** Le bouton « Redémarrer… » de la fiche d'un serveur Pterodactyl ou Pelican (rôle Technicien ou Administrateur)
montre l'état actuel, demande de retaper l'identifiant, envoie l'ordre une seule fois, puis vérifie sur le panel que le serveur est reparti.
Ces panels ne l'autorisent qu'avec une clé **client** (`ptlc_…` ou `pacc_…`) d'un compte administrateur : ajoute-la
dans Réglages › Configuration › Systèmes, ou dans une variable d'environnement nommée par `client_token_env` à la source dans `cairn.json`. Sans elle, Cairn ne mesure et ne redémarre aucun serveur.

**Carte des dépendances.** Mes machines › Machines › Carte des dépendances montre quel hôte porte quelle VM, quel node et combien de clients.
La page d'une machine dit qui prévenir si elle s'arrête, de quoi elle dépend, quels domaines mènent à elle,
quelles sauvegardes sont en retard et quels incidents la concernent.

**Besoins à venir.** Date où il n'y aura plus de place à vendre, et nombre de machines à commander, au rythme des dernières semaines.

**Place restante.** Mes machines › Place restante additionne la mémoire et le disque vendus sur chaque node Pterodactyl ou Pelican,
dit combien de serveurs d'une taille donnée rentrent encore, et conseille le node du prochain.

**Croissance.** Clients › Croissance montre, mois par mois, les clients et services arrivés et partis, la part des clients restés,
leur ancienneté et les derniers départs. Cairn garde un relevé par mois et par facturation, même quand `inventory_ttl` efface les inventaires :
rien n'est affiché avant le premier relevé. Les montants (renouvellements, premiers paiements), tirés du livre des recettes, demandent
l'accès à la comptabilité.

### Adresses IP

Réseau › Adresses IP : inscris tes plages (`203.0.113.0/24`, une seule adresse, IPv6), et Cairn montre ce qui est libre,
utilisé ou réservé, et par qui. « Réserver » met une adresse de côté pour un client, une machine ou un projet, avec une date
de fin si tu veux. Deux personnes ne peuvent pas réserver la même. La recherche par adresse montre aussi la réservation.

Dans les plages inscrites, Cairn signale un conflit quand deux serveurs ont le même port sur une adresse, quand deux clients
ont la même adresse (`D14`), ou quand une adresse réservée sert à autre chose (`D15`). Des serveurs de jeu qui partagent une
adresse avec des ports différents ne sont pas un conflit.

Limites : c'est un registre, Cairn ne configure rien sur le réseau, dans le panel ni chez le fournisseur. Il ne connaît pas
l'adresse des VM Proxmox et ne sonde pas le réseau : « libre » veut dire « personne de connu dessus ». Deux plages ne peuvent
pas se recouvrir, même sur deux sites. Avec WHMCS relié à un panel, règle `panel_type` sur la source, sinon une adresse
partagée peut passer pour un conflit.

### Sous-domaines, tunnels et comptes Cloudflare

La page Réseau montre, pour chaque sous-domaine : le client et le service derrière, le chemin (tunnel Cloudflare,
proxy, IP exposée), le tunnel emprunté et son état, la destination finale, et ce qui cloche (tunnel supprimé ou hors
ligne, route absente, DNS manquant, service arrêté). Les fiches client, service et serveur listent leurs sous-domaines.

Cairn relie un sous-domaine à un service par l'adresse et le port du serveur, le nom de domaine du service ou le nom
du serveur. Un rattachement incertain est marqué « à confirmer » ; un choix fait à la main l'emporte toujours.

Pour lier un compte : Réseau › Domaines, onglet « Comptes Cloudflare », ouvre le lien de création de jeton, vérifie les trois droits en
lecture (`Zone`, `DNS`, `Cloudflare Tunnel`), puis colle le jeton. Il est vérifié, chiffré (AES-256-GCM) et n'est plus
jamais affiché. La clé est dans `cairn.key`, créé à côté de `cairn.json`, ou dans `CAIRN_SECRET_KEY` : sans elle, il
faut lier les comptes à nouveau. Garde-la en lieu sûr, à part de la base.

Limites : Cairn ne change dans un DNS (Cloudflare, OVHcloud, PowerDNS) que la destination d'un enregistrement, après un transfert, quand tu le confirmes. Les routes d'un tunnel réglé sur le serveur (`config.yml`) ne sont pas
visibles par l'API. `cairn stats`, `cairn drift` et `cairn inventory` sans `-save` lisent seulement `cairn.json`,
pas les comptes liés dans la console.

## Ligne de commande

Il faut Go 1.26 ou plus récent pour lancer Cairn depuis les sources. Avec le binaire, remplace `go run ./cmd/cairn` par `cairn`.

```sh
go test ./...                       # tests de contrat, sans aucun serveur réel
cp cairn.example.json cairn.json    # cairn.json est ignoré par git
export CAIRN_PTERO_EU_TOKEN=ptla_...  # clé Application, lecture seule suffit
go run ./cmd/cairn stats
go run ./cmd/cairn inventory        # ajoute -json pour une sortie JSON
go run ./cmd/cairn drift            # rapport d'écarts ; code de sortie 2 si écart grave
go run ./cmd/cairn drift -rules     # liste des règles

# Ces commandes ont besoin de MongoDB (section "store" de cairn.json)
export CAIRN_MONGO_URI=mongodb://cairn:...@localhost:27017/cairn
go run ./cmd/cairn inventory -save                          # garde un historique
go run ./cmd/cairn suspend -service clientxcms:main:1234    # demande confirmation
go run ./cmd/cairn unsuspend -service clientxcms:main:1234
go run ./cmd/cairn audit -since 24h
```

Une action suit toujours le même chemin : plan affiché, identifiant du service à retaper, action dans la facturation, vérification en relisant la facturation puis le panel, et action directe sur le panel seulement après une seconde confirmation. Une entrée d'audit est écrite avant et après chaque écriture ; si MongoDB est injoignable, rien n'est fait.

## Tâches planifiées et suspension des impayés

Cairn peut faire tourner seul l'inventaire, l'import des paiements, un rapport d'écarts quotidien, un rapport
hebdomadaire, les rappels d'échéances à payer et la suspension des services impayés. Tout se règle dans la console (Réglages › Configuration), ou dans `tasks.json` (ignoré par git) :

```sh
cp tasks.example.json tasks.json
go run ./cmd/cairn tasks list                                 # tâches actives et prochain passage
go run ./cmd/cairn tasks run -name drift_report               # lance une tâche tout de suite
go run ./cmd/cairn tasks run -name overdue -simulate          # qui serait suspendu, sans rien toucher
go run ./cmd/cairn tasks serve                                # tourne jusqu'à Ctrl-C
go run ./cmd/cairn web -tasks tasks.json                      # ou à côté de la console
```

Plannings : `every 15m`, `daily 06:00`, `weekly mon 07:00`, à l'heure de `time_zone`. Les rapports
sont écrits dans `reports/` (texte et JSON) et chaque passage est inscrit au journal (`task.<nom>`).

La suspension des impayés (`overdue`) vise les services actifs dont l'échéance est dépassée de plus de
`grace_days` jours. Elle est **en simulation par défaut** : seul `"mode": "apply"` agit. Même en réel,
elle suspend au plus `max_per_run` services par passage (5), ne fait rien s'il y a plus de `abort_above`
candidats (20, signe d'une erreur de facturation), relit chaque service dans la facturation juste avant de le suspendre (un client qui vient de payer est laissé tranquille), respecte les exclusions (service, client, produit) et
passe par le même chemin que `cairn suspend` : facturation d'abord, vérification, journal avant et après.
L'action directe sur le panel n'a lieu que si `panel_fallback` est activé. Détails : [DESIGN.md](DESIGN.md) (5.4 et 5.5).

## API de l'équipe

La console expose une API JSON sous `/api/v1` : lecture de tout ce que montre la console, avec les mêmes filtres,
et les mêmes actions qu'elle. Chaque outil reçoit son propre jeton, limité à ses droits :
`billing`, `infra`, `network`, `audit` en lecture, `billing:write` et `infra:write` pour agir.
Plus fins : `customers` et `finance` (les deux moitiés de `billing`, avec `:write` pour agir), `status` et `issues` en lecture.
Seule une empreinte SHA-256 du jeton est stockée ; création et révocation sont journalisées.
Les jetons se gèrent dans Réglages › Outils reliés › Jetons d'API, ou en ligne de commande :

```sh
go run ./cmd/cairn token create -name grafana -scopes billing,infra -days 365   # affiché une seule fois
go run ./cmd/cairn token list
go run ./cmd/cairn token revoke -id 1a2b3c4d
curl -H "Authorization: Bearer cairn_…" "http://127.0.0.1:8080/api/v1/services?status=active&per_page=50"
```

Les actions sont des `POST` avec un corps JSON, et demandent la même confirmation que la console :

```sh
curl -X POST -H "Authorization: Bearer cairn_…" -H "Content-Type: application/json" \
  -d '{"confirm":"1234"}' "http://127.0.0.1:8080/api/v1/services/clientxcms:main:1234/suspend"
```

| Route | Droit | Effet |
|---|---|---|
| `POST /api/v1/services/{ref}/suspend`, `/unsuspend` | `billing:write` | `confirm` = identifiant du service ; `confirm_server` autorise l'action directe sur le panel si le jeton a aussi `infra:write` |
| `POST /api/v1/finance/entries` | `billing:write` | inscrit une recette ou un achat |
| `POST /api/v1/finance/entries/{seq}/cancel` | `billing:write` | contre-écriture, `confirm` = le numéro |
| `POST /api/v1/finance/entries/{seq}/refund` | `billing:write` | note un remboursement partiel ou total ; `known` = remboursements déjà inscrits (n'envoie pas d'argent) |
| `POST /api/v1/finance/dues/{key}/pay` | `billing:write` | note le paiement d'une échéance (n'envoie pas d'argent) |
| `POST /api/v1/finance/sync` | `billing:write` | importe les factures payées et relit les impayés |
| `POST /api/v1/inventory/refresh` | `infra:write` | relit les sources, enregistre l'inventaire |

La liste complète est dans la console (Réglages › Outils reliés › Documentation API) et en OpenAPI 3.1 sur `/api/v1/openapi.json`,
généré depuis la même table que le routeur. Montants en chaînes décimales (`"12.50"`), 10 requêtes par seconde.
Le journal nomme l'auteur `api:<nom du jeton>/<id>`. L'API (`/api/v1/audit`) et `cairn audit` donnent ces codes tels quels ; la console les dit en mots, et montre le code au survol.

### Prometheus et Grafana

`/api/v1/metrics` donne les chiffres de Cairn au format texte de Prometheus, pour tes tableaux de bord et tes propres alertes :

- avec n'importe quel jeton : état de chaque partie de Cairn, systèmes qui répondent, âge de l'inventaire, clients, services par état, serveurs, ports, anomalies par gravité ;
- avec le droit `infra` : date de la dernière bonne sauvegarde de chaque serveur, VM et conteneur, et dernières mesures des machines. `?servers=1` ajoute les mesures des serveurs des panels, nombreux sur un grand parc.

Aucun nom de client n'y figure. Ce que Cairn ne sait pas est absent, jamais à zéro. Crée un jeton à part, avec `infra` seulement, et range-le dans un fichier :

```yaml
scrape_configs:
  - job_name: cairn
    scrape_interval: 1m
    metrics_path: /api/v1/metrics
    authorization: { credentials_file: /etc/prometheus/cairn.token }
    static_configs: [{ targets: ["127.0.0.1:8080"] }]
```

| Question | Expression |
|---|---|
| Une partie de Cairn est en panne | `cairn_health == 2` |
| Un système ne répond plus | `cairn_source_up == 0` |
| L'inventaire ne se rafraîchit plus | `cairn_inventory_age_seconds > 3600` |
| Une sauvegarde a plus de deux jours | `time() - cairn_backup_last_success_timestamp_seconds > 2 * 86400` |
| Anomalies graves | `cairn_findings{severity="high"} > 0` |

Deux fichiers prêts à l'emploi, dans [`deploy/prometheus`](../deploy/prometheus) :

- `grafana-cairn.json` : un tableau de bord. Dans Grafana, « Dashboards », « New », « Import », puis choisis le fichier. Un graphique vide veut dire que Cairn n'a pas cette mesure,
  ou que le jeton n'a pas le droit `infra`.
- `cairn.rules.yml` : des alertes, à citer dans `rule_files` de `prometheus.yml`. La première prévient quand Cairn lui-même ne répond plus : elle suppose un `job_name` « cairn ».
  Les seuils sont à ajuster, et c'est Alertmanager ou Grafana qui envoie. Cairn prévient déjà de ses anomalies : garde ici ce que tu ne veux pas recevoir deux fois.

Essayés avec de vrais Prometheus 3.17 et Grafana 13.0, sur les données de démonstration.

L'API de l'espace client est à part : [PORTAL.md](PORTAL.md).
