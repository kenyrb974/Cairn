# Connecteurs : ce qui marche, et ce qui a été essayé

Trois niveaux, à ne pas confondre :

- **Essayé** : sur le vrai logiciel, dans une installation de test.
- **Simulé** : tests automatiques et faux serveur qui répond comme la documentation. Un vrai système peut répondre autrement.
  Le 2 janvier 2027, ce que Cairn demande et lit a été comparé à la description que publie chaque éditeur : Cloudflare, OVHcloud, Google Drive, Proxmox VE, Discord et WHMCS.
- **—** : Cairn ne le fait pas avec ce système.

Tous lisent ; seules les colonnes « Agit » et « Mesure » changent.

| Système (`type`) | Lit | Agit | Mesure | Niveau | Version essayée ou attendue |
| --- | --- | --- | --- | --- | --- |
| ClientXCMS (`clientxcms`) | clients, services, factures | suspend, réactive | — | Essayé | 2.17. Tickets, acomptes et soldes : essayés avec le code public de la 2.17.3, sans passer par son installation |
| WHMCS (`whmcs`) | clients, services, factures | suspend, réactive | — | Simulé | |
| Paymenter (`paymenter`) | clients, services, tickets | suspend, réactive, avec l'action directe sur le panel | — | Essayé | 1.6.3. Pas de factures : [pourquoi](FINANCE.md#paymenter) |
| FOSSBilling (`fossbilling`) | clients, services, factures, tickets | suspend, réactive, avec l'action directe sur le panel | — | Essayé | 0.8.9. Ce qui compte comme recette : [FINANCE.md](FINANCE.md#fossbilling) |
| Pterodactyl (`pterodactyl`) | serveurs, nodes, ports, sauvegardes | suspend, redémarre, transfère, sauvegarde | oui, avec une clé client | Essayé | Panel 1.15.3 et 2.0.0-beta.4, Wings 1.13.6 |
| Pelican (`pelican`) | comme Pterodactyl | comme Pterodactyl | comme Pterodactyl | Essayé | Panel 1.0.1, Wings 1.0.0 |
| PufferPanel (`pufferpanel`) | serveurs, nodes, personnes qui y ont accès | redémarre | — | Essayé | 3.0.9, avec un second node. [Ce que PufferPanel ne dit pas](#pufferpanel) |
| Proxmox VE (`proxmox`) | hôtes, VM, conteneurs, disques | redémarre un VPS relié | oui | Simulé | |
| Sauvegardes du panel (`pterodactyl-backups`, `pelican-backups`) | sauvegardes de chaque serveur | — | — | Essayé | |
| Sauvegardes de PufferPanel (`pufferpanel-backups`) | sauvegardes de chaque serveur, sans leur taille | — | — | Essayé | 3.0.9 |
| Sauvegardes de Proxmox VE (`proxmox-backups`) | sauvegardes des VM | — | — | Simulé | |
| Proxmox Backup Server (`pbs`) | sauvegardes | — | — | Essayé | 4.2. Avant la 2.2, une seule racine est lue |
| Cloudflare (`cloudflare`) | domaines, tunnels | change une adresse, sur confirmation | — | Simulé | |
| OVHcloud (`ovh`) | domaines | change une adresse, sur confirmation | — | Simulé | API 1.0 |
| PowerDNS (`powerdns`) | domaines | change une adresse, sur confirmation | — | Essayé | 4.9 ; 4.2 au moins |
| S3 et compatibles (`s3`) | sauvegardes | rend une sauvegarde à un serveur | — | Essayé | Garage |
| Google Drive (`gdrive`) | sauvegardes | rend une sauvegarde à un serveur | — | Simulé | |
| Dossier (`dir`) | sauvegardes | rend une sauvegarde à un serveur | — | Essayé | |
| Prometheus (`prometheus`) | — | — | oui | Essayé | |
| iLO, iDRAC (`redfish`) | état du matériel | — | températures, consommation | Essayé avec le serveur de référence du DMTF et les relevés publics de sept vrais serveurs Dell, HPE, Lenovo et Supermicro | |
| IPMI (`ipmi`) | — | — | températures, consommation | Essayé avec `ipmi_sim` seulement | IPMI 2.0 |
| SNMP (`snmp`) | — | — | consommation, disques des NAS | Essayé avec `snmpd` et des réponses enregistrées de vrais appareils, jamais sur un appareil | v2c et v3 |
| Loki (`loki`) | logs, sur demande | — | — | Essayé | 3.7.11 ; 2.9 au moins |
| Tickets Discord (`discord`) | demandes, sur demande | — | — | Simulé | |

Autour :

| Service | Niveau | Précision |
| --- | --- | --- |
| Connexion externe (OpenID Connect) | Essayé | Keycloak ; connexion et groupes avec Authelia 4.39, connexion seule avec Dex et Gitea. Google et Microsoft : adresses et clés lues sur les vrais services le 2 janvier 2027, connexion jamais essayée |
| Connexion externe (OAuth 2, par une extension) | Essayé | Gitea. Discord : jamais essayé |
| E-mails (SMTP) | Essayé | Mailpit : STARTTLS, TLS direct, mot de passe. Vraies boîtes de réception : jamais essayé |
| Discord, Telegram, webhook | Simulé | Messages et limites comparés aux descriptions publiques de Discord et de Telegram |
| ntfy | Essayé | Serveur ntfy jetable, sujet protégé par un jeton. Notification sur un vrai téléphone : jamais essayée |
| Assistant IA | Essayé | Ollama, modèles `gemma3:4b` et `qwen3:1.7b`. Claude, Mistral et OpenAI : simulés, demandes et réponses comparées aux descriptions publiques des éditeurs |
| Copie de bases | Essayé | MySQL 8, MariaDB 11, PostgreSQL 17 |

## Droits des clés

Donne à chaque clé le strict nécessaire : la lecture suffit tant que Cairn n'agit pas. Clés des sauvegardes : [BACKUPS.md](BACKUPS.md).

| Système | Lecture (inventory, stats, drift) | En plus pour suspend / unsuspend |
|---|---|---|
| ClientXCMS | `customers:index`, `services:index` ; `tickets:index`, `tickets:show` pour les tickets | `services:suspend`, `services:unsuspend` |
| Pterodactyl / Pelican | clé Application en lecture sur servers, nodes, allocations, users | écriture sur servers, aussi pour cloner un serveur |
| PufferPanel | client OAuth2 créé dans le compte d'un administrateur, identifiant dans `identifier_env` et secret dans `token_env`. Il a tous les droits de ce compte : PufferPanel n'a pas de client limité à la lecture qui voie tous les serveurs. Cairn lit, et n'écrit que pour redémarrer un serveur | Pas de suspension. Le même client redémarre |
| WHMCS | rôle API limité à `GetClients`, `GetClientsProducts`, restreint par IP | `ModuleSuspend`, `ModuleUnsuspend` |
| Paymenter | clé d'API administrateur avec `View Users`, `View Services`, `View Products` ; `View Tickets`, `View Ticket Messages` pour les tickets | `Update Services`, et l'écriture sur servers pour la clé du panel |
| FOSSBilling | clé d'API d'un compte d'équipe à part, dont le groupe a `client.view`, `order.view` ; `invoice.view` et `invoice.manage_transactions` pour la comptabilité ; `support.view` pour les tickets. `manage_transactions` permet aussi d'écrire : FOSSBilling n'a pas de droit pour seulement lire les transactions | `order.manage`, et l'écriture sur servers pour la clé du panel |
| Cloudflare | `Zone Read`, `DNS Read` et `Cloudflare Tunnel Read` ; `account` est facultatif, le compte se déduit des zones | `DNS Edit`, facultatif, pour changer les domaines d'un serveur transféré |
| OVHcloud (domaines) | trois clés avec `GET` sur `/domain/zone` et `/domain/zone/*` ; type `ovh`, clé d'application dans `identifier_env`, secret dans `token_env`, clé client dans `client_token_env` | `PUT` sur `/domain/zone/*/record/*` et `POST` sur `/domain/zone/*/refresh`, facultatifs, pour changer les domaines d'un serveur transféré |
| PowerDNS | la clé de l'API (type `powerdns`) ; elle peut tout, à garder sur un réseau privé ou derrière un proxy en https | la même clé, pour les domaines d'un serveur transféré |
| Loki | Aucun droit s'il est sur la même machine ; sinon le mot de passe du reverse proxy, en lecture. Voir [LOGS.md](LOGS.md) | — (lecture seule) |
| Prometheus | Aucun droit s'il est sur la même machine ; sinon le mot de passe du reverse proxy, en lecture. Voir [PERFORMANCES.md](PERFORMANCES.md#tu-as-déjà-prometheus) | — (lecture seule) |
| Redfish (iLO, iDRAC), IPMI, SNMP | Un compte en lecture seule sur chaque appareil : voir [PERFORMANCES.md](PERFORMANCES.md#watts-pannes-matérielles-onduleurs-et-switchs) | — (lecture seule) |
| Proxmox VE | jeton API avec séparation des privilèges, rôle `PVEAuditor` sur `/` ; variable au format `user@realm!tokenid=secret` | `VM.PowerMgmt` sur le VPS à redémarrer |
| MongoDB | — | utilisateur dédié, rôle `readWrite` sur la base `cairn` seulement ; plus étroit avec [MONGODB.md](MONGODB.md) |

Proxmox utilise souvent un certificat auto-signé : copie `/etc/pve/pve-root-ca.pem` du serveur et indique-le dans `ca_file`. `ca_file` fonctionne aussi pour Pterodactyl et Pelican (et leurs sauvegardes) quand le panel a un certificat auto-signé ou signé par ta propre autorité ; le certificat doit couvrir l'adresse utilisée dans `url` (nom ou IP). La vérification TLS n'est jamais désactivée.

## PufferPanel

- PufferPanel n'a pas de suspension. Un service suspendu dont le serveur est là reste donc signalé « serveur toujours actif » : c'est vrai, arrête-le ou
  retire l'accès du client dans le panel.
- Il n'a pas de propriétaire, seulement des personnes qui ont accès à un serveur. S'il n'y en a qu'une, Cairn la prend pour le client ; s'il y en a plusieurs, il
  n'en choisit aucune.
- La facturation ne dit pas quel serveur est à quel service. Un service et un serveur du même client et du même nom sont reliés « probablement » ;
  relie les autres à la main.
- Un serveur réglé sur `0.0.0.0` n'a pas d'adresse connue dans Cairn. Mémoire, disque et place restante ne sont pas donnés par son API : la page Capacité ne dit rien de ses nodes.
- Redémarrer : Cairn demande au panel de ne répondre qu'une fois le serveur reparti, car son API ne dit pas depuis quand il tourne. Un serveur qui met plus de
  45 secondes à s'arrêter donne donc « Résultat inconnu » : regarde-le sur le panel. Au bout d'une minute, PufferPanel renonce et le serveur peut rester éteint.
- Mesures : non, l'API ne dit ni les limites d'un serveur ni depuis quand il tourne. Ses sauvegardes se lisent avec une source
  `pufferpanel-backups` ([BACKUPS.md](BACKUPS.md)). En créer, en restaurer, copier ou cloner un serveur : pas encore.

## Quand un système va mal

- Une source en panne n'arrête pas les autres. La console et l'espace client gardent ce qu'elle disait à sa dernière réponse, 30 jours au plus,
  et chaque page le dit en haut avec la date. Ces données ne servent qu'à l'affichage : ni anomalie, ni alerte, ni suspension n'en est tirée,
  et une suspension ou une copie est refusée tant que la source se tait. Un redémarrage interroge le panel au moment où tu le demandes.
- Une source qui donnait au moins 5 éléments et n'en donne soudain plus aucun est tenue pour une source en erreur pendant 24 h : c'est plus souvent une clé, un proxy
  ou une adresse à revoir qu'un parc vidé. Une réponse qui n'est pas la liste demandée est toujours une erreur.
- Trop de demandes : si le système répond 429 avec un délai d'une minute au plus, Cairn attend ce délai, puis relit. Une écriture n'est jamais refaite toute seule.
- Lecture de routine allégée là où c'est sans risque : voir [CHARGE.md](CHARGE.md#ce-qui-est-relu-à-chaque-passage).
- L'état de chaque lecture est dans **Réglages › État et sauvegarde › État de Cairn**.

## Faire monter un connecteur de niveau

Essaie-le sur une installation de test, jamais d'abord sur ta production. Puis ouvre une issue ou une pull request avec la version du système,
ce qui a marché et ce qui a échoué, sans adresse, clé ni nom de client. Pour en écrire un nouveau : [EXTENSION-SDK.md](EXTENSION-SDK.md),
ou le skill `cairn-adapter-development` s'il doit vivre dans Cairn.
