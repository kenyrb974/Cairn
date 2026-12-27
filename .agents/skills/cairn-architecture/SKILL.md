---
name: cairn-architecture
description: Savoir où placer un changement dans le code Go de Cairn. Flux des données, paquets, interfaces, stockage MongoDB, ajout d'une commande, d'une règle d'écart, d'une route d'API ou d'une tâche planifiée.
---

# Architecture de Cairn

## Flux

```
cairn.json (facultatif) + variables d'environnement
  -> internal/config            lecture et validation, secrets résolus
  -> internal/settings          réglages de la console, prioritaires sur les fichiers
  -> internal/cli/collect.go    un adaptateur par source (buildCollector)
  -> core.Collect               sources lues en parallèle, erreurs et panics rangées dans Inventory.Errors
  -> core.LinkServices          rapprochement service / serveur
  -> drift.Analyze              écarts
  -> CLI, console et API (internal/web), alertes (internal/alert)
```

## Paquets

| Paquet | Rôle |
|---|---|
| `internal/core` | modèle, interfaces, fusion, liens. N'importe ni adaptateur ni base |
| `adapters` | un paquet par système externe |
| `internal/httpx` | client HTTP : délai de 30 s, nouvelles tentatives sur 429, 5xx et connexion coupée pour les lectures seulement ; redirection vers une autre adresse refusée |
| `internal/drift` | règles d'écart |
| `internal/action` | plan, confirmation, exécution et relecture d'une suspension |
| `internal/overdue` | politique des impayés : simulation, plafond, disjoncteur |
| `internal/tasks` | tâches de `tasks.json` et rapports |
| `internal/jobs` | opérations longues lancées par une personne : file, étapes, arrêt, reprise, limite par groupe et priorité (D67). Types déclarés dans `internal/web/jobs.go` ; `Uses` nomme les serveurs touchés |
| `internal/expiry` | fin des domaines (RDAP) et des certificats, rappels |
| `internal/finance` | livre, achats, cotisations, rentabilité, échéances, impayés, relevés bancaires |
| `internal/metrics` | mesures des machines toutes les 5 minutes (`core.Meter`) et leur historique |
| `internal/gamequery` | nombre de joueurs demandé aux serveurs de jeux (D107) |
| `internal/growth` | relevés mensuels des clients et services, arrivées, départs, ancienneté, revenu récurrent |
| `internal/status` | page de statut, mesures, annonces, incidents et leur dossier interne |
| `internal/sla` | disponibilité promise, comptée sur les mesures de `internal/status` |
| `internal/settings` | sources, tâches, alertes, finances et fiches saisies dans la console |
| `internal/cflink`, `internal/secret` | comptes Cloudflare liés dans la console, jetons chiffrés |
| `internal/automate` | automatisations : règles, essai sans effet, historique ; envoie des messages ; ses étapes n'agissent que par `Actions`, que la console fournit |
| `internal/extension` | extensions : installation, surveillance, permissions, événements, isolation |
| `internal/brand`, `internal/distribution` | nom, couleur, logos ; dossier de distribution. Ordre : console, fichiers, distribution, Cairn |
| `sdk` | ce qu'importe l'auteur d'une extension : contrat public `v1`, sans dépendance à `internal` |
| `internal/store` | interfaces ; `internal/store/mongostore` en production, `internal/store/memory` pour les tests |
| `internal/cli` | sous-commandes |
| `internal/web` | console, API, sessions, traductions |
| `internal/portal` | espace client et son API, processus à part (`cairn portal`) |
| `internal/tenant` | ce qu'un client a le droit de voir : `Index.View`, seul point de passage |
| `internal/oidc`, `internal/webkit` | connexion OpenID Connect ; éléments web communs |

## Invariants

- **Capacités par interface.** `core.Collector` lit. Seul un adaptateur qui sait agir implémente `core.Suspender` ou `core.Restarter`. Teste la capacité
  (`x.(core.Suspender)`), jamais le nom du système.
- **Stockage par interfaces optionnelles.** `store.Store` reste petit ; `store.UserStore`, `store.NetworkStore`, `store.SettingsStore`, `finance.LedgerStore` et
  `finance.BillStore` s'obtiennent par assertion. Une nouvelle famille de données suit ce modèle et s'écrit dans `mongostore` **et** `memory`.
- **Une règle sans données fiables se tait** : elle passe par `skip` (« non évaluée ») au lieu d'inventer un écart.
- **Un lien ambigu n'existe pas** : deux candidats, aucun lien.
- **Une seule action à la fois sur les sources** : verrou partagé entre console et tâches (`Server.Busy`).
- **Un seul processus fait le travail de fond d'une base** (`internal/cli/duty.go`) : une nouvelle boucle se lance après `turn.take`, avec les autres, dans `internal/cli/web.go`.
- **Écriture jamais rejouée** : une expiration peut cacher une requête reçue. On relit l'objet pour savoir.
- **Réglages et comptes liés dans la console** : une commande qui enregistre un inventaire appelle `session.attach` (`internal/cli/collect.go`).
  Sinon, leurs données disparaissent de l'inventaire enregistré.
- **Un réglage change sans redémarrage** : `session.sources()` donne les adaptateurs du moment. Ne garde pas l'ancienne liste.
- **Arrêt propre** : SIGTERM et Ctrl-C laissent finir l'écriture en cours. Dans `internal/web`, une action utilise `s.detached(r)`,
  un travail après la réponse `s.background(fn)`. Pas de `go func()` nu : il ne serait ni attendu ni protégé d'un panic.
- `internal/web/web.go` n'a pas de logique métier : elle va dans son paquet, pour servir aussi la CLI et l'API.

## Recettes

**Commande CLI** : fichier dans `internal/cli`, `register(command{…})` dans `init`, options avec `flag`. Lis et écris par `Env`,
jamais par `os.Stdin` ou `os.Getenv`, pour que la commande soit testable.

**Règle d'écart** : prochain code libre, jamais un code déjà utilisé (`D06` est réservé dans la conception). Ajoute-la à `Rules`
et à `Analyze` dans `internal/drift/drift.go`, le texte français à `ruleTextFR` dans `internal/web/pages.go`,
la traduction dans `internal/web/i18n_en.go`, la ligne dans `docs/DESIGN.md` (5.2), et les tests avec et sans source en panne.

**Route d'API** : une entrée dans `apiRoutes` (`internal/web/apispec.go`) alimente à la fois le routeur et OpenAPI. Mets toujours le `Scope`.
Page de console : voir `cairn-ui`.

**Opération longue** : un `jobs.Kind` dans `Server.RegisterJobs`, avec des étapes à clé fixe. `AutoResume` seulement si refaire une étape est sans effet.

**Tâche planifiée** : nom et champ dans `internal/tasks/config.go`, exécution dans `internal/tasks/builtin.go`,
modèle dans `tasks.example.json`. Une tâche qui agit est en simulation par défaut.

**Donnée MongoDB** : index créés à l'ouverture, avec les autres de `mongostore`. Pour transformer des données existantes, ajoute une fonction
**à la fin** de `migrations` dans `internal/store/mongostore/schema.go`, sans modifier les précédentes : rejouable, sans perte, testée sur
une ancienne base. Un nouveau champ reste facultatif. Les champs de `finance.Entry` entrent dans l'empreinte
de chaînage : en ajouter un exige `omitempty`, sinon `cairn finance verify` rejette les livres existants.

## Écarts connus entre `docs/DESIGN.md` et le code

Cite une décision de la section 11 par son titre : ses numéros (D1, D2…) ressemblent à ceux des règles d'écart.

Avancement et limites connues : `docs/ROADMAP.md`. Dans `docs/DESIGN.md`, la section 10 cite `internal/audit/` et `store/mongo/` : l'audit est dans `internal/store/store.go`, la base dans
`internal/store/mongostore`. La collection `drifts` n'existe pas.
Une nouvelle collection s'ajoute aussi à `collections` dans `internal/store/mongostore/selfbackup.go`, sinon elle manquerait aux sauvegardes de Cairn. En cas de doute, le code fait foi.
