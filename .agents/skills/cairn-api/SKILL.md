---
name: cairn-api
description: Ajouter ou modifier une route de l'API de Cairn, côté équipe (jetons cairn_) ou côté client (jetons cairnc_), avec ses droits, son contrat OpenAPI et ses tests.
---

# API de Cairn

Deux API séparées, dans deux processus. Une route n'est jamais partagée entre elles.

| | Équipe | Client |
|---|---|---|
| Processus, jeton | `cairn web`, `cairn_…` | `cairn portal`, `cairnc_…` |
| Table des routes | `apiRoutes` dans `internal/web/apispec.go` | `api()` dans `internal/portal/api.go` |
| Lecture, écriture | `internal/web/api.go`, `internal/web/apiwrite.go` | `internal/portal/apiactions.go` : dépose, la console agit (`internal/web/clientaction.go`) |
| Contrôle | `Scope` de la route | section de l'accès, puis `tenant.View` |
| Contrat | OpenAPI produit depuis la table | tableau de `docs/PORTAL.md` |
| Droits des jetons | `internal/store/tokens.go` | `tenant.NewToken`, `Token.Narrow` |

## Règles

- **`v1` ne fait que grandir** : ajoute un champ ou une route, ne renomme et ne retire rien.
- Mets toujours le `Scope` : vide, la route répond à tout jeton valide.
- Rends un type écrit pour l'API (`…Out`), jamais un objet interne : un champ ajouté au modèle sortirait sans qu'on le voie.
- Erreur : `{"error": {"code", "message"}}`, sans détail interne ; la cause va au journal.
- Ce qui n'est pas mesuré est absent ou annoncé dans `unavailable`, jamais mis à zéro.
- Une écriture appelle la même fonction que la console, avec audit et confirmation (`cairn-security`).
- Un logiciel extérieur, par exemple un panel, doit continuer à marcher si Cairn ne répond pas : l'API complète, elle ne conditionne pas.
- Côté client, une action a sa section à elle (`tenant.SecRestart`), que les accès et jetons existants ne gagnent pas. La console relit tout avant d'agir.
- L'API d'une extension passe par `/api/v1/extensions/{id}/data/` (`cairn-extension-development`).

## Tester

```sh
go test ./internal/web -run API
go test ./internal/portal -run 'API|CrossAccess'
```

Vérifie au moins : sans jeton (401), jeton sans le droit (403), objet inconnu (404), et la réponse complète avec les données de démonstration.
`TestAPIEveryRoute` appelle chaque route GET de l'équipe.
