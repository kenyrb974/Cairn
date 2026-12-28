# Cairn

*[English version](README.en.md)*

Un panel de pilotage open source pour hébergeurs : facturation, panels de jeux, réseau (mise en place rapide de tunnels Cloudflare), supervision, gestion des erreurs, annonces et pages de statut dans une seule vue.

## Objectif

Cairn ne remplace pas les outils existants. Il les relie :

- **Facturation** : ClientXCMS, WHMCS (services, statuts, échéances, suivi financier).
- **Panels de jeux** : Pterodactyl, Pelican (serveurs, nœuds, allocations).
- **Virtualisation** : Proxmox (nœuds, VM et conteneurs).
- **Réseau** : Cloudflare (DNS, mise en place rapide de tunnels Cloudflare), pare-feu des nœuds, IPAM.
- **Supervision et gestion des erreurs** : détection d'anomalies et d'écarts entre systèmes, suivi de l'état des sources, alertes et journalisation des erreurs.
- **Communication et statut** : gestion des annonces, maintenances planifiées et pages de statut (status pages) publiques ou privées.

## Fonctionnalités

1. **Inventaire unifié** : vue centralisée des clients, services, serveurs, nœuds, VM et allocations, avec une recherche unique (nom, e-mail, domaine, `IP:port`) qui dit à qui est une adresse.
2. **Supervision et gestion des erreurs** : détection d'anomalies, rapport d'écarts entre facturation, panels et réseau, et suivi de la santé des sources.
3. **Pages de statut (status pages)** : suivi de disponibilité en temps réel des nœuds, panels et services, historique des incidents et temps de fonctionnement (uptime).
4. **Gestion des annonces et maintenances** : publication d'annonces, fenêtres de maintenance planifiées, mises à jour d'incidents et bandeaux d'information.
5. **Réseau et tunnels Cloudflare** : mise en place rapide de tunnels Cloudflare, suivi DNS et détection d'IP orphelines.
6. **Actions synchronisées et sécurisées** : suspension / réactivation avec confirmation, contrôle d'accès par rôles (CEO, comptable, staff, technicien, administrateur) et journal d'audit complet.
7. **Alertes et intégrations** : alertes Discord, Telegram, e-mail et webhook (anomalie grave, action échouée, source injoignable, puis retour à la normale), API REST JSON (`/api/v1`) avec jetons à droits limités et documentation OpenAPI.
8. **Suivi financier et rentabilité** : livre des recettes, registre des achats, charges par nœud, cotisations et seuil de rentabilité.
9. **Sauvegardes** : liste de toutes les sauvegardes (Proxmox, Proxmox Backup Server, Pterodactyl/Pelican, S3 et compatibles, Google Drive, dossiers locaux ou montés), rattachées aux VM et serveurs, avec alerte quand une sauvegarde manque ou échoue.
I. **Expliquer une panne** : un modèle d'IA de ton choix, local ou en ligne, propose des causes possibles à partir d'un journal ou d'une anomalie. Éteint par défaut, texte masqué et relu avant l'envoi, aucune action ([docs/ASSISTANT.md](docs/ASSISTANT.md)).

## Principes

- **Pilotage, pas remplacement** : chaque système reste maître de ses données.
- **Adaptateurs isolés** : un module par système, avec des tests de contrat par version.
- **Secrets hors dépôt** : aucune clé ni URL de production dans le code.
- **Audit** : chaque action est journalisée.

## Architecture de supervision recommandée

Pour compléter Cairn sur la partie métriques, logs, alertes et santé matérielle :

| Logiciel | Utilisation |
|---|---|
| **Prometheus** | Collecte des métriques |
| **iLO, iDRAC (Redfish), IPMI, SNMP** | Watts, températures et pannes du matériel |
| **Grafana** | Tableaux de bord |
| **Uptime Kuma** | Surveillance des services |
| **Blackbox Exporter** | Tests externes |
| **Loki** | Centralisation des logs |
| **Alertmanager** | Gestion des alertes |
| **Node Exporter** | Métriques système Linux |
| **SMART monitoring** | État des disques |

## Installer sur un serveur

Image Docker, pile Docker Compose avec MongoDB, binaires Linux (amd64, arm64) et unité systemd durcie :
pas à pas, avec le reverse proxy et la liste de sécurité, dans [docs/INSTALL.md](docs/INSTALL.md).

```sh
docker compose -f deploy/compose.yaml run --rm cairn user add -name admin -roles admin -actor "$USER"
docker compose -f deploy/compose.yaml up -d      # console sur 127.0.0.1:8080, derrière ton reverse proxy TLS
```

## Configurer depuis la console

Cairn n'a besoin que de l'adresse de sa base MongoDB (`CAIRN_MONGO_URI`). Tout le reste se règle dans la console, avec un compte
administrateur : **Réglages › Configuration**.

```sh
export CAIRN_MONGO_URI=mongodb://cairn:...@localhost:27017/cairn
go run ./cmd/cairn user add -name admin -roles admin   # mot de passe affiché une fois
go run ./cmd/cairn web                                 # http://127.0.0.1:8080
```

- **Systèmes** : ClientXCMS, WHMCS, Pterodactyl, Pelican, Proxmox, Cloudflare et les sauvegardes. Chaque connexion est testée avant d'être enregistrée.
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
ne se choisit dans la console que parmi ceux autorisés par `CAIRN_BACKUP_DIRS` (voir [docs/BACKUPS.md](docs/BACKUPS.md)).

Les secrets sont chiffrés avant d'être enregistrés et ne sont plus jamais affichés. La [sauvegarde de Cairn](docs/RESTORE.md) contient aussi leur clé (`cairn.key` ou `CAIRN_SECRET_KEY`).

## Démarrer en ligne de commande

Prérequis : Go 1.26 ou plus récent. Les quelques dépendances externes sont dans `go.mod` : pilotes MongoDB, MySQL et PostgreSQL, bibliothèque SFTP, bibliothèques `golang.org/x`.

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

Sources prises en charge : Pterodactyl, Pelican, ClientXCMS, WHMCS (API HTTP publique), Cloudflare, OVHcloud et PowerDNS (en lecture, sauf les domaines d'un serveur transféré) et Proxmox VE (en lecture seule).
Droits minimaux des clés :

| Système | Lecture (inventory, stats, drift) | En plus pour suspend / unsuspend |
|---|---|---|
| ClientXCMS | `customers:index`, `services:index` ; `tickets:index`, `tickets:show` pour les tickets | `services:suspend`, `services:unsuspend` |
| Pterodactyl / Pelican | clé Application en lecture sur servers, nodes, allocations, users | écriture sur servers, aussi pour cloner un serveur |
| WHMCS | rôle API limité à `GetClients`, `GetClientsProducts`, restreint par IP | `ModuleSuspend`, `ModuleUnsuspend` |
| Cloudflare | `Zone Read`, `DNS Read` et `Cloudflare Tunnel Read` ; `account` est facultatif, le compte se déduit des zones | `DNS Edit`, facultatif, pour changer les domaines d'un serveur transféré |
| OVHcloud (domaines) | trois clés avec `GET` sur `/domain/zone` et `/domain/zone/*` ; type `ovh`, clé d'application dans `identifier_env`, secret dans `token_env`, clé client dans `client_token_env` | `PUT` sur `/domain/zone/*/record/*` et `POST` sur `/domain/zone/*/refresh`, facultatifs, pour changer les domaines d'un serveur transféré |
| PowerDNS | la clé de l'API (type `powerdns`) ; elle peut tout, à garder sur un réseau privé ou derrière un proxy en https | la même clé, pour les domaines d'un serveur transféré |
| Loki | Aucun droit s'il est sur la même machine ; sinon le mot de passe du reverse proxy, en lecture. Voir [docs/LOGS.md](docs/LOGS.md) | — (lecture seule) |
| Prometheus | Aucun droit s'il est sur la même machine ; sinon le mot de passe du reverse proxy, en lecture. Voir [docs/PERFORMANCES.md](docs/PERFORMANCES.md#tu-as-déjà-prometheus) | — (lecture seule) |
| Redfish (iLO, iDRAC), IPMI, SNMP | Un compte en lecture seule sur chaque appareil : voir [docs/PERFORMANCES.md](docs/PERFORMANCES.md#watts-pannes-matérielles-onduleurs-et-switchs) | — (lecture seule) |
| Proxmox VE | jeton API avec séparation des privilèges, rôle `PVEAuditor` sur `/` ; variable au format `user@realm!tokenid=secret` | — (aucune action en v1) |
| MongoDB | — | utilisateur dédié, rôle `readWrite` sur la base `cairn` seulement ; plus étroit avec [docs/MONGODB.md](docs/MONGODB.md) |

Proxmox utilise souvent un certificat auto-signé : copie `/etc/pve/pve-root-ca.pem` du serveur et indique-le dans `ca_file`. `ca_file` fonctionne aussi pour Pterodactyl et Pelican (et leurs sauvegardes) quand le panel a un certificat auto-signé ou signé par ta propre autorité ; le certificat doit couvrir l'adresse utilisée dans `url` (nom ou IP). La vérification TLS n'est jamais désactivée.

Une action suit toujours le même chemin : plan affiché, identifiant du service à retaper, action dans la facturation, vérification en relisant la facturation puis le panel, et action directe sur le panel seulement après une seconde confirmation. Une entrée d'audit est écrite avant et après chaque écriture ; si MongoDB est injoignable, rien n'est fait.
La conception complète est dans [docs/DESIGN.md](docs/DESIGN.md).

## Tickets de support

La page Tickets réunit les demandes ouvertes dans ClientXCMS et sur Discord, avec les services du client à côté. Cairn les lit sans rien enregistrer ;
seuls les rôles CEO, Staff et Administrateur les voient. Mise en route : [docs/TICKETS.md](docs/TICKETS.md).

## Suivi financier

Cairn tient ton **livre des recettes** et ton **registre des achats** à partir des factures payées
de ClientXCMS et WHMCS, sans les remplacer, et calcule mois par mois cotisations URSSAF, CFE,
charges (nœuds, licences Plesk / cPanel, charges récurrentes), résultat et seuil de rentabilité.
Détails et sources des taux : [docs/FINANCE.md](docs/FINANCE.md).

```sh
cp finance.example.json finance.json          # ignoré par git : tes chiffres restent chez toi
go run ./cmd/cairn finance sync               # importe les factures payées (sans doublon)
go run ./cmd/cairn finance ledger             # livre des recettes ; -kind purchase pour les achats ; -csv
go run ./cmd/cairn finance report -year 2026  # filtres : -node, -offer, -source, -category ; -csv, -json
go run ./cmd/cairn finance dues               # ce qu'il faut payer (URSSAF, CFE, fournisseurs) et les clients en retard
go run ./cmd/cairn finance add-purchase -date 2026-02-15 -amount 49,90 -supplier OVH -method card -ref FR-123 -category matériel
go run ./cmd/cairn finance cancel -seq 12 -reason "doublon"   # écriture d'annulation, jamais de modification
go run ./cmd/cairn finance refund -seq 12 -amount 1,50 -date 2026-02-15 -reason "panne"   # note un remboursement déjà fait, partiel ou total
go run ./cmd/cairn finance verify             # vérifie que rien n'a été modifié
```

Permissions en plus : `invoices:index` pour ClientXCMS, `GetInvoices` et `GetInvoice` pour WHMCS.

Deux pages aident à fixer tes prix et à déclarer :

- **Offres et prix** : coût de chaque offre selon sa taille, prix calculé avec ta marge, les frais et les cotisations, ou prix forcé, et ce qu'il te reste.
- **Cotisations** : chiffre d'affaires à déclarer à l'URSSAF, taux, estimation et date limite de chaque période.

Dans la console, six pages suivent qui paye, quand et avec quoi :

- **À payer** : échéances URSSAF et CFE calculées depuis `finance.json` (section `dues`), factures fournisseurs, une fois ou répétées.
  « Noter le paiement » garde le moyen (CB, virement…), la carte ou le compte utilisé, et inscrit l'écriture dans le livre.
- **Impayés clients** : factures en attente de ClientXCMS et WHMCS et paiements attendus saisis à la main, du plus gros retard au plus récent.
- **Règlements** : tout ce qui est entré et sorti, par moyen de paiement et par compte.
- **Banque** : import des relevés Shine (OFX) et Vivid Business (CAMT.053), comparés au livre ; ce qui manque s'inscrit en deux clics.
- **Trésorerie** : solde attendu en fin de mois sur 3, 6 ou 12 mois, si tout est renouvelé et en version prudente.
- **Résiliations et simulation** : quels services s'arrêtent, quand et dans quelles offres ; essai d'un nouveau prix ou d'une promotion, sans rien changer.
- **Par machine** : ce que chaque machine rapporte, ce qu'elle coûte, et combien de clients il lui manque.
- **Contrôles** : services jamais facturés, payés deux fois, suspendus alors qu'ils sont payés, vendus à un autre prix que l'offre.

Cairn **note** les paiements, il n'envoie jamais d'argent. Les montants URSSAF et CFE sont des estimations.

## Sauvegardes

Cairn liste les sauvegardes de Proxmox VE (vzdump), Proxmox Backup Server, Pterodactyl / Pelican,
des buckets S3 et compatibles (Backblaze B2, Wasabi, R2, Scaleway, OVHcloud, MinIO), de Google Drive
et de tout dossier local ou monté (rclone, NFS, SFTP). Il les rattache aux VM et aux serveurs,
et signale ce qui n'a pas de sauvegarde récente (D11), une dernière sauvegarde en échec (D12)
ou une source qui ne reçoit plus rien (D13). Lecture seule : rien n'est créé, restauré ni supprimé.
Configuration de chaque source : [docs/BACKUPS.md](docs/BACKUPS.md).

```sh
go run ./cmd/cairn backups                # les 50 plus récentes ; -n 0, -source, -json
go run ./cmd/cairn backups -coverage      # dernière sauvegarde de chaque VM et serveur
```

## Sauvegarder Cairn lui-même

Réglages › Sauvegarde de Cairn : une copie chiffrée de la base, des clés, des fichiers et des extensions, chaque nuit et à la demande. Chaque copie est relue avant d'être gardée.
La restauration vérifie le fichier, montre ce qui change et garde une copie de l'état actuel. Détails : [docs/RESTORE.md](docs/RESTORE.md).

```sh
go run ./cmd/cairn selfbackup create               # sauvegarde maintenant
go run ./cmd/cairn selfbackup verify  <fichier>    # relit tout, ne change rien
go run ./cmd/cairn selfbackup test                 # sauvegarde, restaure à côté, relit, efface
go run ./cmd/cairn selfbackup restore <fichier>    # Cairn arrêté ; montre le plan puis demande
sudo cairn update apply                              # met à jour une installation systemd, voir docs/MISE-A-JOUR.md
sudo cairn update rollback                           # revient à la version d'avant
```

## Page de statut et annonces

La page `/statut` montre l'état des composants que tu choisis (panel, facturation, nodes, VM, tunnels), leur disponibilité
sur 90 jours et de 24 heures à 12 mois tous ensemble, les incidents, les maintenances et les annonces. Elle est privée tant que tu ne la publies pas,
et ne contient que les noms et textes marqués publics. Réglages dans Clients › Statut et annonces, onglets Page de statut et Annonces et incidents.
Ce qui est mesuré, calcul de la disponibilité et reverse proxy : [docs/STATUS.md](docs/STATUS.md).

Le **centre d'incidents** suit chaque panne, même non déclarée : chronologie, clients à prévenir, bilan. La **disponibilité promise** (SLA) compare
tes engagements à ce qui a été mesuré, avec tes exclusions, et montre le temps non mesuré : [docs/SLA.md](docs/SLA.md).

## Espace client

`cairn portal` sert un site à part, pour tes clients : leurs services, sauvegardes, protections, statistiques, notifications et collaborateurs,
plus une API. Il peut s'installer comme une application sur iPhone et Android, avec des notifications. Si tu le permets, un client redémarre aussi ses serveurs, et crée, télécharge ou restaure leurs sauvegardes. Chacun ne voit que ce qui est à lui, et la console n'a pas besoin d'être publique.
Connexion par mot de passe, par un fournisseur OpenID Connect ou depuis ton propre site. Mise en route : [docs/PORTAL.md](docs/PORTAL.md).

## Ta propre version

Mets ton nom, ton logo et ta couleur dans la console (Réglages, Configuration, Apparence). Pour refaire la même installation ailleurs, avec
tes extensions et tes réglages par défaut, garde le tout dans un dossier : une distribution. Le code de Cairn ne change pas, les mises à jour
continuent. Guide : [docs/DISTRIBUTION.md](docs/DISTRIBUTION.md).

## Extensions

Une extension ajoute à Cairn une page, un bloc du tableau de bord, une route d'API ou une réaction aux événements.
C'est un programme à part, isolé, qui ne lit que ce que tu approuves et ne peut rien modifier dans tes systèmes par Cairn.
Elle peut aussi relier un système que Cairn ne connaît pas : ses serveurs sont alors mesurés, redémarrés et sauvegardés comme les autres, à la demande de Cairn.
Elle peut au plus te proposer une action, que tu approuves ou refuses. Un administrateur peut permettre d'avance les redémarrages et les sauvegardes, avec un nombre par heure.
Installation depuis la console (Réglages, Extensions) ou avec `cairn extensions`.

Utiliser : [docs/EXTENSIONS.md](docs/EXTENSIONS.md). Écrire la sienne : [docs/EXTENSION-SDK.md](docs/EXTENSION-SDK.md).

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
candidats (20, signe d'une erreur de facturation), respecte les exclusions (service, client, produit) et
passe par le même chemin que `cairn suspend` : facturation d'abord, vérification, journal avant et après.
L'action directe sur le panel n'a lieu que si `panel_fallback` est activé. Détails : [docs/DESIGN.md](docs/DESIGN.md) (5.4 et 5.5).

## Console web

Sous Windows, double-clique sur `start.bat` : il compile Cairn, charge tes jetons depuis `cairn.env.bat`
(modèle : `cairn.env.example.bat`, ignoré par git), lance la console et ouvre le navigateur.
Au premier lancement il crée `cairn.env.bat` : mets-y l'adresse MongoDB, le reste se règle dans la console.
`start.bat compte` crée ton compte administrateur. `start.bat demo` montre la console avec des données
et des systèmes fictifs (comptes `demo`, `ceo`, `comptable`, `staff` et `technicien`, mot de passe `demo-cairn-2026` : un par rôle) : tu peux y tester les actions sans risque.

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

**Recherche.** Dès deux caractères, le champ en haut de chaque page propose les clients, services, serveurs, machines (physiques et virtuelles) et
domaines qui correspondent, y compris par adresse IP. Flèches pour choisir, Entrée pour ouvrir, Échap pour fermer. Chacun ne voit que ce que son rôle peut ouvrir.

**Redémarrer un serveur.** Le bouton « Redémarrer… » de la fiche d'un serveur Pterodactyl ou Pelican (rôle Technicien ou Administrateur)
montre l'état actuel, demande de retaper l'identifiant, envoie l'ordre une seule fois, puis vérifie sur le panel que le serveur est reparti.
Ces panels ne l'autorisent qu'avec une clé **client** (`ptlc_…` ou `pacc_…`) d'un compte administrateur : ajoute-la
dans Réglages › Configuration › Systèmes, ou dans une variable d'environnement nommée par `client_token_env` à la source dans `cairn.json`. Sans elle, Cairn ne mesure et ne redémarre aucun serveur.

**Performances.** Technique › Performances suit le processeur, la mémoire, le disque et le réseau des hôtes, VM, conteneurs et stockages
Proxmox VE, et des serveurs Pterodactyl et Pelican (avec une clé client), sur un an. Rien à installer sur les machines ; un agent facultatif
ajoute les températures, tous les disques et les machines sans Proxmox VE. Voir [docs/PERFORMANCES.md](docs/PERFORMANCES.md) et [docs/AGENT.md](docs/AGENT.md).

**Séparer les clients d'un node.** `cairn netguard`, facultatif, s'installe sur un node et empêche les conteneurs de se joindre entre eux, sauf les liens que tu choisis
dans la console ou dans un fichier, par exemple un proxy et ses serveurs. Il observe d'abord sans rien bloquer. Voir [docs/NETGUARD.md](docs/NETGUARD.md).

**Transférer un serveur.** « Copier sur un autre serveur… » envoie les fichiers d'un serveur Pterodactyl ou Pelican sur un autre, d'un node ou d'un panel à l'autre,
compare chaque fichier, puis te laisse garder ou revenir en arrière. Il peut reprendre les variables de démarrage et les tâches planifiées, copier les bases MySQL, MariaDB et PostgreSQL, puis relier le service au nouveau serveur. Le serveur de départ n'est jamais modifié. Un serveur d'un autre hébergeur s'importe depuis son panel, une archive ou un accès SFTP. Voir [docs/TRANSFERTS.md](docs/TRANSFERTS.md).

**Procédures.** Écris une fois ce qu'il faut faire quand un problème arrive. Cairn propose la procédure sur l'anomalie concernée et garde qui a fait quoi. Voir [docs/PROCEDURES.md](docs/PROCEDURES.md).

**Carte des dépendances.** Mes machines › Machines › Carte des dépendances montre quel hôte porte quelle VM, quel node et combien de clients.
La page d'une machine dit qui prévenir si elle s'arrête, de quoi elle dépend, quels domaines mènent à elle,
quelles sauvegardes sont en retard et quels incidents la concernent.

**Besoins à venir.** Date où il n'y aura plus de place à vendre, et nombre de machines à commander, au rythme des dernières semaines.

**Place restante.** Technique › Place restante additionne la mémoire et le disque vendus sur chaque node Pterodactyl ou Pelican,
dit combien de serveurs d'une taille donnée rentrent encore, et conseille le node du prochain.

**Croissance.** Clients › Croissance montre, mois par mois, les clients et services arrivés et partis, la part des clients restés,
leur ancienneté et les derniers départs. Cairn garde un relevé par mois et par facturation, même quand `inventory_ttl` efface les inventaires :
rien n'est affiché avant le premier relevé. Les montants (renouvellements, premiers paiements), tirés du livre des recettes, demandent
l'accès à la comptabilité.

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
même si le fournisseur est en panne. Mise en route : [docs/INSTALL.md](docs/INSTALL.md#connexion-de-léquipe-par-un-fournisseur-externe).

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
Les anciennes adresses (`/clients`, `/finance`…) redirigent vers les nouvelles.
Console de démonstration sans `start.bat` : `CAIRN_WEB_DEMO=127.0.0.1:8099 go test ./internal/web -run TestDemoServe -timeout 0`.

### Adresses IP

Technique › Adresses IP : inscris tes plages (`203.0.113.0/24`, une seule adresse, IPv6), et Cairn montre ce qui est libre,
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

Pour lier un compte : Technique › Comptes Cloudflare, ouvre le lien de création de jeton, vérifie les trois droits en
lecture (`Zone`, `DNS`, `Cloudflare Tunnel`), puis colle le jeton. Il est vérifié, chiffré (AES-256-GCM) et n'est plus
jamais affiché. La clé est dans `cairn.key`, créé à côté de `cairn.json`, ou dans `CAIRN_SECRET_KEY` : sans elle, il
faut lier les comptes à nouveau. Garde-la en lieu sûr, à part de la base.

Limites : Cairn ne change dans un DNS (Cloudflare, OVHcloud, PowerDNS) que la destination d'un enregistrement, après un transfert, quand tu le confirmes. Les routes d'un tunnel réglé sur le serveur (`config.yml`) ne sont pas
visibles par l'API. `cairn stats`, `cairn drift` et `cairn inventory` sans `-save` lisent seulement `cairn.json`,
pas les comptes liés dans la console.

## API

La console expose une API JSON sous `/api/v1` : lecture de tout ce que montre la console, avec les mêmes filtres,
et les mêmes actions qu'elle. Chaque outil reçoit son propre jeton, limité à ses droits :
`billing`, `infra`, `network`, `audit` en lecture, `billing:write` et `infra:write` pour agir.
Plus fins : `customers` et `finance` (les deux moitiés de `billing`, avec `:write` pour agir), `status` et `issues` en lecture.
Seule une empreinte SHA-256 du jeton est stockée ; création et révocation sont journalisées.
Les jetons se gèrent dans Réglages › Jetons d'API, ou en ligne de commande :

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

La liste complète est dans la console (Réglages › Documentation API) et en OpenAPI 3.1 sur `/api/v1/openapi.json`,
généré depuis la même table que le routeur. Montants en chaînes décimales (`"12.50"`), 10 requêtes par seconde.
Le journal nomme l'auteur `api:<nom du jeton>/<id>`.

## Alertes

Cairn prévient sur Discord, Telegram, par e-mail ou sur n'importe quel webhook quand :

| Événement | `events` | Quand |
|---|---|---|
| Anomalie grave | `drift` | un écart de gravité haute apparaît (D01, D02, D09, D10), puis quand il est résolu |
| Source injoignable | `source` | une source ne répond plus à l'actualisation, puis quand elle répond de nouveau |
| Action échouée | `action` | une suspension ou réactivation échoue ou reste à moitié faite, un import de paiements ou une actualisation échoue, une tâche planifiée échoue, ou la suspension des impayés s'arrête d'elle-même (trop de candidats) |
| Incident | `incident` | un incident déclaré ou suivi avec « Prévenir l'équipe » ; une panne mesurée depuis 5 minutes sans incident, puis sa fin |
| Échéance à payer | `due` | 7, 3 et 1 jours avant la date limite, le jour même, puis chaque semaine de retard (tâche planifiée `dues_reminder`) |
| Expiration | `expiry` | un domaine finit dans 30 jours ou un certificat dans 14 (réglable), puis à 14, 7, 3 et 1 jours, le dernier jour, et chaque semaine ensuite ; une fois quand une date attendue reste illisible trois passages de suite ; quand c'est renouvelé (tâche planifiée `expiry`) |
| Copie à valider | `transfer` | la copie d'un serveur est finie et attend que tu la gardes ou que tu reviennes en arrière |
| Saturation | `capacity` | un processeur, ou la mémoire d'un hôte ou d'un conteneur, reste à 90 % en moyenne pendant une heure ; un disque atteint 90 % ou sera plein dans 30 jours à son rythme ; un processeur ou un disque est trop chaud ou s'annonce en panne, un RAID est dégradé, ou un agent ne répond plus ; quand c'est terminé (voir [PERFORMANCES.md](docs/PERFORMANCES.md)) |
| Adresse surveillée | `check` | un site, un port ou un nom DNS que tu surveilles ne répond plus, puis quand il répond de nouveau ([docs/STATUS.md](docs/STATUS.md#adresses-surveillées)) |

Les canaux se règlent dans la console, ou se déclarent dans la section `alerts` de `cairn.json` (voir `cairn.example.json`). Comme pour les sources,
le fichier ne contient aucun secret : il nomme la variable d'environnement qui contient l'adresse du webhook,
le jeton du bot ou le mot de passe SMTP.

```json
"alerts": {
  "repeat": "6h",
  "channels": [
    {"type": "discord", "url_env": "CAIRN_DISCORD_WEBHOOK"},
    {"type": "telegram", "token_env": "CAIRN_TELEGRAM_TOKEN", "chat_id": "-1001234567890", "events": ["drift", "source"]},
    {"type": "email", "smtp": "smtp.example.com:587", "username": "cairn@example.com", "password_env": "CAIRN_SMTP_PASSWORD",
     "from": "Cairn <cairn@example.com>", "to": ["ops@example.com"], "events": ["action"]},
    {"type": "webhook", "name": "uptime", "url_env": "CAIRN_ALERT_WEBHOOK"}
  ]
}
```

- **Discord** : Paramètres du salon › Intégrations › Webhooks, copie l'URL dans la variable. Les mentions (`@everyone`) sont toujours désactivées.
- **Telegram** : crée un bot avec @BotFather, ajoute-le au groupe ; `chat_id` est l'identifiant du groupe ou du canal.
- **E-mail** : port 465 en TLS direct, sinon STARTTLS obligatoire (seul un serveur SMTP sur la même machine peut s'en passer).
- **Webhook** : un `POST` JSON (`kind`, `title`, `lines`, `resolved`, `time`, `text`) vers l'adresse donnée.
- `events` limite un canal à certains événements (tous par défaut). `repeat` rappelle un problème qui dure (6 h par défaut, `"0"` pour ne jamais rappeler).

Une anomalie ou une panne n'est envoyée qu'une fois, puis rappelée selon `repeat`, et un message signale son retour à la normale.
La surveillance suit chaque actualisation de l'inventaire : `cairn web` la fait seul toutes les 15 minutes, au rythme choisi dans la console.
Un canal en échec est noté dans la sortie de `cairn web` et n'empêche pas les autres.

```sh
go run ./cmd/cairn alert test                 # envoie un message de test sur chaque canal
go run ./cmd/cairn drift -alert               # pour une tâche planifiée : envoie les écarts graves et les sources en erreur
go run ./cmd/cairn web -refresh 15m           # surveille en continu
```

## Automatisations

Tes propres règles, écrites dans la console (Réglages, Automatisations) : « quand une sauvegarde échoue, écris sur Discord »,
avec un seuil, une durée, des heures, un essai sans rien envoyer et un historique. Elles peuvent aussi enchaîner des étapes, comme redémarrer un serveur, avec l'accord d'une personne ou, si un administrateur le permet, sans attendre.
Détails : [docs/AUTOMATIONS.md](docs/AUTOMATIONS.md).

## Licence

Apache License 2.0. Voir [LICENSE](LICENSE) et [NOTICE](NOTICE).

## Mention d'origine

Par convention, un déploiement de Cairn affiche en bas de page « Propulsé par Cairn » avec un lien vers ce dépôt. Cette mention n'est pas imposée par la licence ; elle est demandée par les mainteneurs.

## Contribuer

Les contributions sont bienvenues. Ouvre d'abord une issue pour discuter d'un changement important.
