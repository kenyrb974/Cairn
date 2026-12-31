# Connecteurs : ce qui marche, et ce qui a été essayé

Trois niveaux, à ne pas confondre :

- **Essayé** : sur le vrai logiciel, dans une installation de test.
- **Simulé** : tests automatiques et faux serveur qui répond comme la documentation. Un vrai système peut répondre autrement.
- **—** : Cairn ne le fait pas avec ce système.

Tous lisent ; seules les colonnes « Agit » et « Mesure » changent.

| Système (`type`) | Lit | Agit | Mesure | Niveau | Version essayée ou attendue |
| --- | --- | --- | --- | --- | --- |
| ClientXCMS (`clientxcms`) | clients, services, factures | suspend, réactive | — | Essayé | Tickets : simulé |
| WHMCS (`whmcs`) | clients, services, factures | suspend, réactive | — | Simulé | |
| Paymenter (`paymenter`) | clients, services, tickets | suspend, réactive, avec l'action directe sur le panel | — | Essayé | 1.6.3. Pas de factures : [pourquoi](FINANCE.md#paymenter) |
| Pterodactyl (`pterodactyl`) | serveurs, nodes, ports, sauvegardes | suspend, redémarre, transfère, sauvegarde | oui, avec une clé client | Essayé | Panel 1.15.3, Wings 1.13.6 |
| Pelican (`pelican`) | comme Pterodactyl | comme Pterodactyl | comme Pterodactyl | Essayé | Panel 1.0.1, Wings 1.0.0. L'espace client et l'import depuis un autre hébergeur : simulés |
| Proxmox VE (`proxmox`) | hôtes, VM, conteneurs, disques | redémarre un VPS relié | oui | Simulé | |
| Sauvegardes du panel (`pterodactyl-backups`, `pelican-backups`) | sauvegardes de chaque serveur | — | — | Essayé | |
| Sauvegardes de Proxmox VE (`proxmox-backups`) | sauvegardes des VM | — | — | Simulé | |
| Proxmox Backup Server (`pbs`) | sauvegardes | — | — | Simulé | Avant la 2.2, une seule racine est lue |
| Cloudflare (`cloudflare`) | domaines, tunnels | change une adresse, sur confirmation | — | Simulé | |
| OVHcloud (`ovh`) | domaines | change une adresse, sur confirmation | — | Simulé | API 1.0 |
| PowerDNS (`powerdns`) | domaines | change une adresse, sur confirmation | — | Essayé | 4.9 ; 4.2 au moins |
| S3 et compatibles (`s3`) | sauvegardes | rend une sauvegarde à un serveur | — | Essayé | Garage |
| Google Drive (`gdrive`) | sauvegardes | — | — | Simulé | |
| Dossier (`dir`) | sauvegardes | rend une sauvegarde à un serveur | — | Essayé | |
| Prometheus (`prometheus`) | — | — | oui | Essayé | |
| iLO, iDRAC (`redfish`) | état du matériel | — | températures, consommation | Simulé | |
| IPMI (`ipmi`) | — | — | températures, consommation | Essayé avec `ipmi_sim` seulement | IPMI 2.0 |
| SNMP (`snmp`) | — | — | consommation | Essayé avec `snmpd` seulement | v2c et v3 |
| Loki (`loki`) | logs, sur demande | — | — | Essayé | 3.7.11 ; 2.9 au moins |
| Tickets Discord (`discord`) | demandes, sur demande | — | — | Simulé | |

Autour :

| Service | Niveau | Précision |
| --- | --- | --- |
| Connexion externe (OpenID Connect) | Essayé | Keycloak. Microsoft et Google : jamais essayés |
| E-mails (SMTP) | Essayé | sans TLS, sur la même machine |
| Discord, Telegram, webhook | Simulé | |
| Assistant IA | Simulé | aucun vrai modèle |
| Copie de bases | Essayé | MySQL 8, MariaDB 11, PostgreSQL 17 |

## Quand un système va mal

- Une source en panne n'arrête pas les autres. Ses données manquent jusqu'à la lecture suivante réussie, et chaque page le dit en haut.
- Trop de demandes : si le système répond 429 avec un délai d'une minute au plus, Cairn attend ce délai, puis relit. Une écriture n'est jamais refaite toute seule.
- Lecture de routine allégée là où c'est sans risque : voir [CHARGE.md](CHARGE.md#ce-qui-est-relu-à-chaque-passage).
- L'état de chaque lecture est dans **Réglages › État et sauvegarde › État de Cairn**.

## Faire monter un connecteur de niveau

Essaie-le sur une installation de test, jamais d'abord sur ta production. Puis ouvre une issue ou une pull request avec la version du système,
ce qui a marché et ce qui a échoué, sans adresse, clé ni nom de client. Pour en écrire un nouveau : [EXTENSION-SDK.md](EXTENSION-SDK.md),
ou le skill `cairn-adapter-development` s'il doit vivre dans Cairn.
