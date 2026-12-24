---
name: cairn-extension-development
description: État et exigences du futur système d'extensions de Cairn. À lire avant de concevoir ou coder le framework, un manifest, un SDK, le bus d'événements ou une extension. Rien n'est encore codé.
---

# Extensions Cairn

## État : rien n'est codé

Il n'existe ni gestionnaire, ni manifest, ni SDK, ni bus d'événements, ni commande `cairn extensions`. Vérifie :

```sh
grep -rniE "manifest_version|extensions" --include=*.go cmd internal adapters
```

Si la recherche ne trouve rien, **n'écris pas d'extension** et n'invente ni API ni format : dis que le framework manque. Pour relier un
système aujourd'hui, écris un adaptateur (`cairn-adapter-development`). Pour un outil externe, utilise l'API `/api/v1`.

## Exigences fixées pour la conception

- Extensions dans des **processus séparés**, avec un protocole versionné (HTTP, RPC ou gRPC, à trancher). Pas de dépendance exclusive aux
  plugins Go `.so`. Docker reste facultatif.
- Une extension en panne ou muette n'arrête jamais le noyau.
- États : `installed`, `starting`, `running`, `stopping`, `disabled`, et `failed`, `incompatible`, `updating`.
- Manifest versionné et validé strictement : identifiant unique, SemVer, compatibilité, dépendances, permissions, événements.
- Permissions approuvées par l'administrateur avant activation, et de nouveau si une mise à jour en demande plus.
- Jamais accordés d'office : administration, MongoDB, secrets des adaptateurs, jetons d'autres extensions, disque entier, socket Docker, root.
- Un processus séparé n'est pas une isolation suffisante : limites de ressources, délais, réseau et fichiers contrôlés selon la plateforme.
- Archives hostiles refusées : `..`, chemins absolus, liens symboliques, taille démesurée. Sommes de contrôle et signatures vérifiées.
- Une interface d'extension n'injecte rien dans les pages d'administration.
- Hors périmètre : marketplace, paiement, extensions métier complexes avant validation du framework.

## Points d'appui existants

| Besoin | Code |
|---|---|
| Jetons révocables à droits limités | `internal/store/tokens.go` |
| Contrat et contrôle des droits de l'API | `internal/web/apispec.go` |
| Journal avant et après une opération | `internal/action/action.go`, `internal/store/store.go` |
| Apparition et fin d'un problème, source d'événements possible | `internal/alert/alert.go` |
| Permissions déclarées dans une seule table | `internal/store/perms.go` |
| Secrets chiffrés | `internal/secret/secret.go` |
| Sous-commandes | `internal/cli/cli.go` |

## Avant de coder le framework

Lis d'abord `docs/ROADMAP.md` : ordre des lots et ce qui manque encore au noyau. Fais valider le protocole, le manifest, les permissions et l'isolation par plateforme, puis note la décision dans `docs/DESIGN.md`,
section 11. Commence par le manifest et sa validation. **Réécris ce skill** dès que le premier contrat est codé : commandes réelles,
schéma, SDK et extension d'exemple.
