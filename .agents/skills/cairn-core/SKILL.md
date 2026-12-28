---
name: cairn-core
description: Comprendre Cairn, le lancer en démonstration sans système réel, et utiliser sa ligne de commande ou son API sans risque. À lire en premier, ou pour toute question sur une commande cairn, un jeton d'API ou une référence de service.
---

# Cairn : prise en main et utilisation

## Vocabulaire

- **Source** : un système branché, dans la console (Réglages › Configuration) ou dans `cairn.json`. La console gagne sur les fichiers.
- **Saisi à la main** : client, service ou machine ajouté dans la console, référence `manual:saisie:<id>`. Ni écart de facturation ni suspension.
- **Référence** : `système:instance:id`, par exemple `clientxcms:main:1234`. L'identifiant est celui du système, jamais inventé.
- **Service** : abonnement côté facturation. **Serveur** : serveur de panel. **VM** : à part, une VM n'est pas un serveur client.
- **Lien** : service relié à un serveur. *Sûr* (`mapping`, `external_id`, `server_hint`) ou *probable* (`email+name`), ce dernier étant interdit pour une action.
- **Extension** : programme isolé ajouté à Cairn, qui lit ce que l'administrateur a approuvé (`cairn-extension-development`).
- **Distribution** : dossier (nom, logo, extensions, réglages par défaut) désigné par `CAIRN_DISTRIBUTION` (`docs/DISTRIBUTION.md`).
- **Écart** : anomalie avec un code stable, `D01` à `D17`. Liste : `cairn drift -rules`.

## Lancer sans aucun système réel

```sh
CAIRN_WEB_DEMO=127.0.0.1:8099 go test ./internal/web -run TestDemoServe -count=1 -timeout 0 -v
```

Sous Windows : `start.bat demo`. Comptes `demo` (administrateur), `ceo`, `comptable`, `staff` et `technicien`,
mot de passe `demo-cairn-2026`. Les actions y marchent, sur des systèmes fictifs.
Avec `CAIRN_PORTAL_DEMO=127.0.0.1:8098` en plus, l'espace client de démonstration s'ouvre aussi.
La commande ne rend pas la main : lance-la en arrière-plan. Sans argument, `start.bat` utilise les **vrais** systèmes.

## Commandes selon leur effet

Compile avec `go build -o cairn ./cmd/cairn`, ou remplace `cairn` par `go run ./cmd/cairn`.

| Effet | Commandes |
|---|---|
| Aucun contact extérieur | `cairn help`, `cairn version`, `cairn drift -rules`, `cairn <commande> -h`, `extensions validate`, `extensions new`, `extensions keygen`, `extensions pack`, `extensions sign`, `distribution init`, `distribution check` |
| Lit les vrais systèmes | `stats`, `inventory`, `drift`, `backups` |
| Lit la base Cairn | `audit`, `finance ledger`, `finance report`, `finance dues`, `finance verify`, `token list`, `user list`, `extensions list`, `extensions info`, `extensions permissions`, `extensions logs` |
| Écrit dans la base Cairn | `inventory -save`, `finance sync`, `finance add-receipt`, `finance add-purchase`, `finance cancel`, `user add`, `user roles`, `user passwd`, `user disable`, `user 2fa-off`, `token create`, `token revoke`, `tasks run` (selon la tâche), `web` (toutes les 15 min, sauf `-refresh 0`) |
| Sauvegarde Cairn | `selfbackup create`, `list`, `verify` ; `test` écrit une copie provisoire dans la base, puis l'efface ; `extract` écrit les clés en clair |
| **Remplace toute la base** | `selfbackup restore` : jamais sans accord explicite, jamais en tapant la confirmation à la place de la personne |
| Interroge GitHub | `extensions updates`, `extensions update`, `extensions install github:…` |
| **Change ou lance le code d'un tiers** | `extensions install`, `enable`, `restart`, `config`, `update`, `rollback`, `disable`, `revoke`, `uninstall` ; `web` lance celles qui sont approuvées |
| Envoie des messages | `alert test`, `drift -alert`, et `web` ou une tâche en échec si des alertes sont configurées |
| **Agit sur un service client** | `suspend`, `unsuspend`, `tasks run -name overdue`, `tasks serve`, `web` quand la tâche `overdue` est en mode `apply` |

Au démarrage, `web` et `tasks serve` mettent la base à jour et notent au journal les actions interrompues.
`cairn portal` sert l'espace client (`docs/PORTAL.md`) : lecture seule sur les systèmes, mais il écrit en base (comptes, accès, jetons, journal).
`cairn web` ouvre une console d'où l'on peut agir sur les vrais systèmes. À partir de la deuxième ligne du tableau, il faut une demande
explicite de la personne. Pour les extensions, l'envoi de messages et les actions, montre d'abord la commande exacte
et attends son accord. Pour les impayés, commence par `cairn tasks run -name overdue -simulate` : aucun service n'est suspendu.

`drift` sort avec le code 2 s'il reste un écart grave : ce n'est pas une panne.
`-json` donne une sortie lisible par un programme pour `stats`, `inventory`, `drift` et `backups`.

## API

Base `/api/v1`, en-tête `Authorization: Bearer cairn_…`. Contrat complet : `GET /api/v1/openapi.json`, sans jeton.

- Droits de lecture : `customers`, `finance`, `infra`, `network`, `status`, `issues`, `audit`, `extensions` ; `billing` réunit clients et finances.
  Droits d'écriture : `customers:write`, `finance:write`, `billing:write`, `infra:write`.
- Demande le droit le plus étroit, en lecture et à durée courte. Prends un droit d'écriture seulement si la tâche l'exige.
- L'espace client a sa propre API et ses propres jetons (`cairnc_…`) : ne les mélange pas avec ceux de la console.
- Listes paginées (`page`, `per_page`), réponse `data` et `meta`. Limite : 10 requêtes par seconde.
- `POST /api/v1/services/{ref}/suspend` exige `customers:write` et `confirm` = identifiant du service. `confirm_server` autorise en plus l'action directe sur
  le panel, avec `infra:write`. C'est à la personne de fournir ces valeurs.
- `POST /api/v1/inventory/refresh` relit toutes les sources et écrit dans la base : ce n'est pas une simple lecture.

## Ce que Cairn ne fait pas

- Il ne paie rien et ne se connecte à aucune banque : il enregistre les paiements et importe des relevés exportés à la main.
- Il ne crée ni tunnel ni enregistrement DNS : la page Réseau et les comptes Cloudflare liés servent à lire. Seule la destination d'un enregistrement existant change, après un transfert confirmé.
- La collecte ne touche à aucune sauvegarde de client : en créer une ou la remettre est une action, demandée par une personne.
- La page de statut ne sonde pas les machines : son état vient de l'inventaire, des adresses surveillées (`internal/probe`) et des incidents déclarés (`docs/STATUS.md`).

Pas encore codés : règle `D06`, commande `cairn check`, adaptateur IPAM externe, pare-feu, métriques Prometheus. Vérifie avec `grep` et
`docs/ROADMAP.md` : cette liste peut avoir vieilli.
