---
name: cairn-extension-development
description: Écrire, tester, signer ou installer une extension Cairn, ou modifier le framework d'extensions (manifeste, permissions, événements, SDK, isolation, superviseur). Pour relier un nouveau système externe, prendre plutôt cairn-adapter-development.
---

# Extensions Cairn

Une extension est un **programme à part**, dans n'importe quel langage. `cairn web` la lance, l'isole et la surveille. Les deux échangent
des lignes JSON-RPC 2.0 sur l'entrée et la sortie standard (contrat `v1`). Elle lit ce que l'administrateur a approuvé et n'agit que sur les serveurs qu'elle apporte, sur ordre de Cairn.

## Choisir la bonne voie

| Besoin | Voie |
|---|---|
| Relier un nouveau panel, une facturation, un DNS, sans toucher au code de Cairn | extension avec `inventory:provide…` et un `Connector` (serveurs, sauvegardes, copie de fichiers, domaines, clients, services) |
| Le même, avec paiements ou factures | la même extension avec `payments:provide` et `Connector.Invoices` |
| Page, bloc du tableau de bord, réponse d'API, réaction à un événement, travail régulier | extension |
| Page pour les clients, dans l'espace client | extension avec `portal:page`, un programme lancé par client |
| Prévenir un client, par les canaux qu'il a choisis | extension avec `portal:notify` et `c.Notify` |
| Savoir si un serveur répond aux joueurs | extension avec `servers:probe` et `c.Probe` |
| Commande à taper sur le serveur | extension avec `cli:command`, un programme lancé par commande |
| Import, export, rapport : plus de quelques secondes | extension avec `jobs:run`, suivie dans « Opérations » |
| Faire suspendre, réactiver, redémarrer ou sauvegarder | extension avec `actions:propose` : elle demande, une personne décide, ou un administrateur l'a permis d'avance (redémarrage, sauvegarde) |
| Agir seule sur un système, lire la comptabilité ou les comptes | impossible par extension : aucune permission n'existe |
| Outil externe qui interroge Cairn | API `/api/v1` (`cairn-core`) |

## Quoi lire

Ouvre seulement la ligne utile. Ne recopie pas ces documents ailleurs.

| Question | Fichier |
|---|---|
| Première extension, champs du manifeste, permissions, délais, blocs de page, codes d'erreur | `docs/EXTENSION-SDK.md` |
| Types d'événements, contenu, livraison | `docs/EVENTS.md` |
| Commandes, états, mise à jour | `docs/EXTENSIONS.md` |
| Barrières, risques restants, test de chaque scénario | `docs/EXTENSION-SECURITY.md` |
| Toutes les formes échangées | `sdk/protocol/protocol.go` |
| Modèle à copier : complet, webhook signé, connecteur, sans SDK | `examples/cairn-extension-example`, `examples/cairn-extension-webhook`, `examples/cairn-extension-docker`, `examples/hello-python` |

## Écrire une extension

1. Pars de `cairn extensions new <dossier> -id ... -author ...` (`-lang python`, `-portal`), ou d'un exemple. Une extension a son propre dossier ou dépôt : elle n'importe que `sdk` et `sdk/protocol`, jamais `internal/`.
2. Remplis `cairn-extension.json`. L'`id` ne change plus jamais. Demande le moins de permissions possible : tout est accepté ou tout est refusé.
3. Compile et vérifie, sans rien installer :

```sh
go run github.com/kenyrb974/cairn/sdk/cairn-build   # dans le dossier de l'extension, vers dist/
cairn extensions validate dist
cairn extensions try dist                           # la lance avec des données inventées ; Fetch contacte vraiment
cairn extensions pack dist
```

4. Essaie-la dans la console de démonstration (`cairn-core`), jamais d'abord sur une vraie installation.

Pièges :

- La sortie standard appartient au dialogue. Journal : `c.Logf` ou la sortie d'erreur, sans secret ni donnée de client.
- Pas de réseau, pas d'écriture sur le disque, pas d'autre programme. Données : `c.Set` ; requêtes HTTP : `c.Fetch`.
- Un événement peut arriver deux fois, avec le même `id` et `attempt` supérieur à 1. Délais et cas où il faut relire la liste dans `Start` : `docs/EVENTS.md`.
- Les fonctions sont appelées en même temps : protège l'état partagé.
- Une page est une liste de blocs, sans HTML. Un formulaire (`ui:form`) est un bloc que Cairn dessine et vérifie.
- `Connector.State` doit lire le système à chaque appel : c'est ce qui prouve un redémarrage.
- Avec `inventory:customers` et `network:...`, des données personnelles peuvent sortir. Dis-le clairement à la personne.

**Installer, approuver, configurer ou retirer** une extension sur une vraie installation demande l'accord de la personne. C'est elle qui lit les
permissions et retape l'identifiant. N'ajoute pas `-allow-unsigned` ni `allow_unconfined` de toi-même. La clé créée par `keygen` est un secret :
ne l'affiche pas et ne la mets pas dans un dépôt. Publier une version sur GitHub demande aussi un accord.

## Modifier le framework

| Partie | Code |
|---|---|
| Manifeste et compatibilité | `internal/extension/manifest.go`, `docs/extension-manifest.schema.json` |
| Création et essai pour les auteurs | `internal/extension/project.go`, `internal/extension/tryout.go`, `internal/cli/extension_author.go` |
| Commandes | `internal/extension/command.go`, `extRun` dans `internal/cli/extension_author.go` |
| Canaux de mise à jour, versions GitHub | `internal/extension/channel.go`, `internal/extension/github.go` |
| Dépendances et incompatibilités | `internal/extension/relations.go` |
| Liste fermée des permissions | `internal/extension/perms.go` |
| Installation, approbation, réglages, retour arrière (`Admin`) | `internal/extension/admin.go` |
| Lancement, pannes, essai d'une mise à jour (`Supervisor`) | `internal/extension/supervisor.go` |
| Réponses aux demandes de l'extension | `internal/extension/host.go` |
| Factures et paiements apportés | `internal/extension/invoices.go` |
| Actions proposées | `internal/extension/propose.go`, `internal/web/proposals.go` |
| Événements, file dans la base | `internal/extension/events.go`, `internal/store/events.go` |
| Contrôle des pages et des droits de qui regarde | `internal/extension/view.go`, `internal/web/extensions.go` |
| Tableaux triables, graphiques | `internal/web/extension_blocks.go`, `internal/webkit/chart.go` |
| Formulaires | `internal/extension/form.go`, `extensionForm` dans `internal/web/extensions.go` |
| Travaux longs | `internal/extension/job.go`, `jobRow` dans `internal/web/jobs.go` |
| Webhooks et événements entre extensions | `internal/extension/hook.go`, `extensionHook` dans `internal/web/extensions.go` |
| Traductions du manifeste | `internal/extension/translate.go` |
| Page d'un client, dans l'espace client | `internal/extension/portal.go`, `internal/portal/extension.go` |
| Formulaire d'un client | `internal/extension/entry.go`, `internal/tenant/entry.go`, lecture des champs dans `internal/webkit/form.go` |
| Client prévenu | `internal/extension/notify.go`, `internal/tenant/notice.go`, `extensionNotices` dans `internal/portal/extension.go` |
| Test de connexion, adresses privées | `internal/extension/network.go`, `internal/gamequery` |
| Droits d'un collaborateur sur ces pages | `internal/tenant/access.go`, `pageChoices` dans `internal/portal/pages.go` |
| Requêtes sortantes | `internal/extension/fetch.go` |
| Archives et signatures | `internal/extension/archive.go`, `internal/extension/pack.go` |
| Isolation par plateforme | `internal/extension/sandbox` |
| Commandes, stockage | `internal/cli/extensions.go`, `internal/store/extensions.go` |

Invariants :

- **`v1` ne fait que grandir** : on ajoute un champ, un événement ou un type de bloc, on ne renomme et on ne retire rien.
- `Admin` écrit en base ce que veut l'administrateur ; `Supervisor`, dans `cairn web`, l'applique. Console et commandes passent par `Admin`.
- Chaque demande vérifie le jeton **puis** la permission. Une donnée nouvelle a sa permission, sa phrase d'approbation et son droit de console (`consolePerms`).
- Le programme lancé pour un client ne reçoit que ses données : n'y ajoute ni inventaire, ni stockage hors de ses clés (`@customer/`), ni permission (`portalPerm`).
- Aucune permission d'écriture, de comptabilité, de compte ou de secret sans décision de la personne, notée dans `docs/DESIGN.md`.
- Tout ce qui vient d'une extension est hostile : taille, nombre et délai bornés, texte seulement.
- Sans isolation complète, Cairn refuse de lancer. Ne transforme pas ce refus en avertissement.
- Un changement du manifeste touche le code Go, le schéma JSON, `docs/EXTENSION-SDK.md` et les exemples.

Décision d'origine : « Extensions », dans `docs/DESIGN.md`, section 11. Prévu plus tard : `docs/ROADMAP.md`. Pas de marketplace.

## Tester

```sh
go test ./internal/extension/... ./sdk/...
go test ./internal/web ./internal/cli -run Extension
CAIRN_TEST_SANDBOX=required go test ./internal/extension/...   # Linux avec Landlock, compte ordinaire
```

Sans `CAIRN_TEST_SANDBOX=required`, les tests d'isolation peuvent être **ignorés** : un « ok » ne prouve alors rien. Un changement de sécurité ajoute
ou adapte le test de son scénario, listé dans `docs/EXTENSION-SECURITY.md`.

Sous Linux arm64, les tests passent dans la CI, isolation comprise. **Pas encore essayé** : une vraie version publiée sur GitHub, dont un dépôt de plusieurs extensions. Ne présente pas ce cas comme validé.
