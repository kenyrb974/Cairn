---
name: cairn-client-portal
description: Modifier l'espace client de Cairn (cairn portal), ses pages, ses comptes, ses collaborateurs, sa connexion externe ou son API, sans jamais montrer à un client ce qui est à un autre.
---

# Espace client

Un processus à part (`cairn portal`), seul exposé à internet, en lecture seule sur les systèmes. Usage et limites : `docs/PORTAL.md`.

## Où est quoi

| Besoin | Fichier |
|---|---|
| Ce qu'un client a le droit de voir | `internal/tenant/view.go` (`Index.View`, seul point de passage) |
| Ce que la console enregistre pour l'espace client | `tenant.NewIndex`, puis `PublishPortal` et `PortalCustomer` dans `internal/store/mongostore/portal.go` |
| Comptes, accès, invitations, jetons, réglages | `internal/tenant/access.go`, règles dans `internal/tenant/store.go` |
| Routes, contrôle de chaque requête, menu | `internal/portal/portal.go` |
| Connexion, OpenID Connect | `internal/portal/auth.go`, `internal/oidc` |
| E-mails | `internal/portal/mail.go`, textes dans `internal/tenant/mail.go`, envoi dans `internal/mailer` |
| Application mobile, notifications sur téléphone | `internal/portal/app.go`, scripts dans `internal/portal/app`, appareils dans `internal/tenant/device.go`, envoi dans `internal/webpush`, icône dans `internal/brand/appicon.go` |
| Ouverture avec Face ID ou l'empreinte | `internal/portal/passkey.go`, vérification dans `internal/passkey`, règles dans `internal/tenant/passkey.go` |
| Double authentification | `internal/portal/twofactor.go` |
| Sessions | `internal/portal/session.go` ; ce que la base en garde : `internal/tenant/session.go` |
| Connexion depuis le site de l'hébergeur | `internal/portal/site.go` |
| Demandes des clients | `internal/portal/requests.go`, `internal/tenant/request.go`, côté équipe `internal/web/transfer_requests.go` |
| Cession d'un service à un autre client | `internal/portal/handovers.go`, `internal/tenant/handover.go`, côté équipe `internal/web/handovers.go` |
| Pages et formulaires | `internal/portal/pages.go`, `internal/portal/templates` |
| API client | `internal/portal/api.go`, `internal/portal/apiactions.go` |
| Action d'un client | dépôt : `internal/portal/action.go` ; contrôle et exécution : `internal/web/clientaction.go` |
| Traductions | `internal/portal/english.go` |
| Pages d'extensions | `internal/portal/extension.go`, `internal/extension/portal.go` |
| Droits du compte MongoDB | `deploy/mongo-portal.js`, les mêmes dans `portalRights` (`internal/store/mongostore/reach.go`) |
| Refus au démarrage | `internal/cli/portal_safety.go` |
| Réglages faits par l'équipe | `internal/web/portal.go` |

## Règles

- N'importe ni `internal/web`, ni `internal/action`, ni un adaptateur (`TestPortalImports`).
- Une donnée nouvelle passe par `tenant.View`. N'y mets ni identifiant interne, ni machine, ni adresse privée, ni lien « probable ».
- L'espace client ne lit jamais l'inventaire, seulement le document du client dans `portal_index` (`PortalCustomer`). Un champ ajouté à `tenant.Service` y est enregistré : augmente
  `indexFormat` si son sens change, et complète `TestStoredIndex`.
- Une page s'inscrit avec `s.member(section, …)`, une route d'API avec `s.token(section, …)`. Cacher un bouton n'est pas un contrôle.
- Ce qui est à un autre client répond comme ce qui n'existe pas : 404.
- Un collaborateur n'a jamais plus que le titulaire et perd son accès avec lui. Le compte et l'accès sont relus à chaque requête.
- Une session tombe avec ce qui l'a ouverte : mot de passe changé, connexion externe retirée, fournisseur supprimé.
- Une nouvelle collection ou écriture demande un droit de plus dans `deploy/mongo-portal.js`. Sans ce droit, le reste doit marcher : une
  installation existante ne relance pas ce script d'elle-même. Dis-le dans `docs/PORTAL.md`.
- Les clients sont vouvoyés, l'équipe est tutoyée.

## Tester

```sh
go test ./internal/tenant ./internal/portal
```

`newBench` (`internal/portal/portal_test.go`) donne Alice, Bob et un fournisseur OpenID Connect fictif. `TestIsolationSweep`
(`isolation_test.go`) envoie toutes les adresses et tous les formulaires d'Alice depuis le compte de Bob, puis d'un collaborateur limité.
Il échoue si une nouvelle route avec un identifiant n'y est pas essayée : donne-lui une adresse d'Alice. Ne l'ajoute à `openRoutes` que si elle n'appartient à aucun client.
