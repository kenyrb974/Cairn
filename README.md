<div align="center">
  <img src="./assets/banner.svg" width="100%" alt="Cairn — Console d’exploitation pour hébergeurs" />
</div>

<br />

<p align="center">
  <a href="./LICENSE"><img src="https://img.shields.io/badge/Licence-Apache%202.0-0d0c14?style=flat-square&labelColor=6d28d9" alt="Licence Apache 2.0" /></a>
  <a href="./go.mod"><img src="https://img.shields.io/badge/Stack-Go%20%2B%20MongoDB-0d0c14?style=flat-square&labelColor=1e1b2e" alt="Go et MongoDB" /></a>
  <a href="./docs/INSTALL.md"><img src="https://img.shields.io/badge/Deploy-Docker%20%7C%20systemd-0d0c14?style=flat-square&labelColor=1e1b2e" alt="Docker et systemd" /></a>
  <a href="./README.en.md"><img src="https://img.shields.io/badge/Langue-English%20version-0d0c14?style=flat-square&labelColor=1e1b2e" alt="English README" /></a>
</p>

<br />

**Cairn** est une console open-source écrite en **Go** (avec **MongoDB**) conçue pour les hébergeurs et administrateurs d’infrastructure.

Elle ne remplace pas vos outils existants : elle les connecte, croise leur état, signale les écarts, déclenche vos alertes, centralise votre suivi financier et expose une page de statut ainsi qu’un espace client isolé.

<br />

### `01` &nbsp;Vue d’ensemble

<div align="center">
  <img src="./assets/architecture.svg" width="100%" alt="Architecture de Cairn" />
</div>

<br />

### `02` &nbsp;Fonctionnalités

| Module | Ce que fait Cairn |
| :--- | :--- |
| **Inventaire & dérive** | Agrège vos services, nœuds et VM, compare facturation et panels, et remonte les incohérences (ex. service impayé toujours actif). |
| **Actions auditées** | Permet d’exécuter et de tracer les actions courantes (suspension, réactivation, redémarrage, migration) depuis une seule interface. |
| **Console & portail client** | Sépare la console interne (`cairn web`) de l’espace client (`cairn portal`) où vos clients consultent leurs services, stats et sauvegardes. |
| **Page de statut** | Publie des pages de statut publiques ou privées avec historique sur 90 jours, incidents et maintenances planifiées. |
| **Alertes** | Envoie les alertes de capacité, pannes et échecs d’actions via **Discord**, **Telegram**, **ntfy**, **webhook** ou **email**. |
| **Comptabilité** | Suit les factures, le registre des achats et des estimations pour micro-entreprise française (URSSAF, CFE). |
| **Extensions & API** | Expose une API REST JSON `/api/v1` (tokens à portée limitée, OpenAPI) et un SDK Go (`JSON-RPC 2.0` sur stdio). |

<br />

### `03` &nbsp;Connecteurs pris en charge

| Catégorie | Systèmes |
| :--- | :--- |
| **Facturation** | `ClientXCMS` &nbsp;`WHMCS` &nbsp;`Paymenter` &nbsp;`FOSSBilling` |
| **Panels de jeux / serveurs** | `Pterodactyl` &nbsp;`Pelican` &nbsp;`PufferPanel` (lecture) |
| **Virtualisation & réseau** | `Proxmox VE` &nbsp;`Cloudflare` (DNS & Tunnels) &nbsp;`OVHcloud` &nbsp;`PowerDNS` |
| **Sauvegardes** | Panels &nbsp;`Proxmox VE` &nbsp;`Proxmox Backup Server` &nbsp;`S3` &nbsp;`Google Drive` &nbsp;dossier |
| **Mesures & logs** | `Prometheus` &nbsp;`Redfish` (iLO, iDRAC) &nbsp;`IPMI` &nbsp;`SNMP` &nbsp;`Loki` |
| **Notifications** | `Discord` &nbsp;`Telegram` &nbsp;`ntfy` &nbsp;`Webhook` &nbsp;`SMTP` |

<br />

### `04` &nbsp;Démarrage rapide (Docker Compose)

```bash
git clone https://github.com/kenyrb974/Cairn.git cairn && cd cairn

cp deploy/env.example deploy/.env               # Mots de passe MongoDB
cp deploy/cairn.env.example deploy/cairn.env    # Tokens API des sources
cp cairn.example.json deploy/cairn.json         # Sources et canaux d'alerte

chmod 600 deploy/.env deploy/cairn.env
```

Renseignez `MONGO_ROOT_PASSWORD` et `CAIRN_MONGO_PASSWORD` dans `deploy/.env`, vos tokens dans `deploy/cairn.env` et, si vous connectez des comptes depuis la console, une clé `CAIRN_SECRET_KEY` (ex. `openssl rand -base64 32`).

Créez le premier compte administrateur et démarrez la stack :

```bash
docker compose -f deploy/compose.yaml run --rm cairn user add -name admin -roles admin --actor "$USER"
docker compose -f deploy/compose.yaml up -d
```

La console écoute par défaut sur `127.0.0.1:8080`. Placez un reverse proxy (Caddy, Nginx ou Traefik) devant pour gérer TLS.

> **Sans Docker :** un service Linux est fourni dans `deploy/systemd/cairn.service`. Pour un essai local en développement, utilisez `go run ./cmd/cairn` ou `start.bat` sous Windows. Détails complets dans [docs/INSTALL.md](./docs/INSTALL.md).

<br />

### `05` &nbsp;Documentation

**Utiliser Cairn**

| Guide | Contenu |
| :--- | :--- |
| [docs/INSTALL.md](./docs/INSTALL.md) | Déploiement Docker Compose, binaire Linux + `systemd`, reverse proxy, sécurité |
| [docs/CONSOLE.md](./docs/CONSOLE.md) | Console, comptes et rôles, ligne de commande, tâches planifiées, API de l’équipe |
| [docs/CONNECTEURS.md](./docs/CONNECTEURS.md) | Ce que chaque connecteur sait faire, s’il a été essayé sur un vrai système, droits des clés |
| [docs/ALERTES.md](./docs/ALERTES.md) | Discord, Telegram, ntfy, e-mail, webhook : ce qui prévient, et quand |
| [docs/PORTAL.md](./docs/PORTAL.md) | Espace client et son API |
| [docs/STATUS.md](./docs/STATUS.md) | Page de statut, incidents, adresses surveillées |
| [docs/TRANSFERTS.md](./docs/TRANSFERTS.md) | Copier, cloner, importer et exporter un serveur |
| [docs/PERFORMANCES.md](./docs/PERFORMANCES.md) | Mesures des machines et des serveurs, matériel |
| [docs/AUTOMATIONS.md](./docs/AUTOMATIONS.md) | Tes propres règles, et ce qu’elles ont le droit de faire |
| [docs/PROCEDURES.md](./docs/PROCEDURES.md) | Procédures d’intervention |
| [docs/FINANCE.md](./docs/FINANCE.md) | Livre des recettes, cotisations, rentabilité |
| [docs/TICKETS.md](./docs/TICKETS.md) | Tickets de support |
| [docs/BACKUPS.md](./docs/BACKUPS.md) | Sauvegardes de tes clients |
| [docs/ASSISTANT.md](./docs/ASSISTANT.md) | Assistant IA, et ce qui lui est caché |

**L’exploiter en production**

| Guide | Contenu |
| :--- | :--- |
| [docs/MISE-A-JOUR.md](./docs/MISE-A-JOUR.md) | Mettre à jour, et revenir en arrière |
| [docs/DEPANNAGE.md](./docs/DEPANNAGE.md) | Quand quelque chose ne marche pas : messages, causes, remèdes |
| [docs/RESTORE.md](./docs/RESTORE.md) | Sauvegarder et restaurer Cairn lui-même |
| [docs/MONGODB.md](./docs/MONGODB.md) | Comptes et droits de la base |
| [docs/HAUTE-DISPONIBILITE.md](./docs/HAUTE-DISPONIBILITE.md) | Deux Cairn sur une base, relais après une panne |
| [docs/CHARGE.md](./docs/CHARGE.md) | Mesures sur un grand parc |

**Développer**

| Guide | Contenu |
| :--- | :--- |
| [docs/EXTENSIONS.md](./docs/EXTENSIONS.md) | Installer et surveiller une extension |
| [docs/EXTENSION-SDK.md](./docs/EXTENSION-SDK.md) | Écrire une extension avec le SDK |
| [docs/EXTENSION-SECURITY.md](./docs/EXTENSION-SECURITY.md) | Isolation, permissions, signature |
| [docs/DISTRIBUTION.md](./docs/DISTRIBUTION.md) | Ta propre version : nom, logo, extensions, sans fork |
| [docs/DESIGN.md](./docs/DESIGN.md) | Architecture et décisions |
| [docs/ROADMAP.md](./docs/ROADMAP.md) | Avancement et limites connues |

Ce qui change d’une version à l’autre : [CHANGELOG.md](./CHANGELOG.md). Pour contribuer : [CONTRIBUTING.md](./CONTRIBUTING.md).

<br />

### `06` &nbsp;Licence

Distribué sous licence **[Apache License 2.0](./LICENSE)** — créé par [Keny Reboul (kenyrb974)](https://github.com/kenyrb974) et utilisé en production autour de [Void Hosting](https://www.void-hosting.fr).
