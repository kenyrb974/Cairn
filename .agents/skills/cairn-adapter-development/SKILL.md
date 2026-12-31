---
name: cairn-adapter-development
description: Ajouter ou modifier un adaptateur Cairn vers un système externe (panel, facturation, hyperviseur, DNS, sauvegarde). Contrat à respecter, étapes de branchement, fixtures et tests de contrat.
---

# Développer un adaptateur

## Avant de coder

- Pars de la documentation officielle de l'API et note la version visée. Ne devine pas un champ : signale-le « à vérifier ».
- Liste les droits **minimaux** de la clé. Commence en lecture seule ; l'écriture est un second changement, validé à part.
- Lis l'adaptateur le plus proche. Le plus court est `adapters/proxmox/proxmox.go`. Pagination : `adapters/pterodactyl/pterodactyl.go`.
  Action : `adapters/pterodactyl/actions.go`. Sauvegardes : `adapters/pbs/pbs.go`.

## Contrat

`core.Collector` : `Name()` (nom dans la configuration), `System()` (type stable), `Kind()`, `Collect(ctx)`.

- `Collect` ne modifie rien et remplit seulement ce que le système connaît dans `core.Partial`.
- Passe par `internal/httpx` : `GetJSON`, `GetWith` (requête signée ou réponse non JSON), `PostFormRead` (API qui lit en POST, comme WHMCS).
- Lis **toutes** les pages. Une page en échec rend une erreur, pas une liste partielle : elle créerait de faux écarts.
- Propage `ctx` et ajoute le contexte à l'erreur avec `%w`, sans jeton, ni URL signée, ni corps complet.
- Vérifie un identifiant avant de le mettre dans une URL (`strconv.Atoi`, `url.PathEscape`).
- `core.SourceRef` reprend l'identifiant natif. VM et conteneurs vont dans `VMs`, pas dans `Servers`, sinon D03 les croit orphelins.
- Une redirection vers une autre adresse est refusée, et une écriture n'en suit aucune : corrige l'URL, ne contourne pas `internal/httpx`.
- Certificat privé : `WithCAFile`. Ne désactive jamais la vérification TLS.

Tickets de support : `core.TicketReader`, modèles `adapters/discord` et `adapters/clientxcms/tickets.go`. Rien d'un ticket ne va dans `Collect`, sauf leur nombre.
Redémarrer un serveur : `core.Restarter`, avec `internal/action/restart.go`.
Pour suspendre, l'adaptateur implémente `core.Suspender` et la relecture (`core.ServiceReader` ou `core.ServerReader`), avec `Post` ou
`PostFormWrite`, jamais rejoués. L'appel passe toujours par `action.Runner`. Un « 200 OK » ne prouve rien : c'est la relecture qui compte.
Sans réponse claire, le résultat est `unknown` au journal, jamais « réussi ».

## Brancher un nouveau type

1. `adapters/<système>/` : l'adaptateur et ses tests.
2. `internal/cli/collect.go` : un `case` dans `buildCollector`.
3. `internal/config/config.go` : un champ dans `Source` seulement si nécessaire, avec sa validation. Les clés inconnues sont refusées.
   Un type de sauvegarde s'ajoute aussi à `BackupTypes`.
4. Pour le régler dans la console : `SourceTypes` et ses contrôles dans `internal/settings/source.go`, le formulaire dans `internal/web/settings.go`.
5. `internal/web/funcs.go` : nom affiché dans `systemNames`.
6. `cairn.example.json` si le type mérite un exemple : `internal/config/example_test.go` vérifie que le fichier reste valide.
7. Droits de la clé dans `docs/CONNECTEURS.md` et `README.en.md`, API et choix dans `docs/DESIGN.md`, ou `docs/BACKUPS.md` pour une sauvegarde.

## Fixtures et tests

Réponses dans `testdata/<système>/<version>/`. Ce qui est écrit à la main va dans `cas-limites/`, avec sa provenance dans `testdata/README.md`. Préfère une vraie réponse **anonymisée** : courriels en `@example.com`, IP dans
`203.0.113.0/24` ou `198.51.100.0/24`, aucun jeton ni domaine réel. Une fixture écrite à la main est signalée comme telle, jamais
présentée comme une capture. N'appelle pas toi-même le système de la personne pour en obtenir une.

Avec `net/http/httptest`, vérifie au moins :

- URL, méthode et en-tête d'authentification attendus ; toute autre méthode fait échouer le test ;
- pagination sur au moins deux pages ;
- conversion vers le modèle, champs absents ou nuls compris ;
- 401 ou 403, 429 puis succès, 5xx persistant, JSON invalide ;
- pour une action : la bonne route, un seul envoi, identifiant invalide refusé.

Dans un test d'erreur, mets `MaxRetries` à 0 ou `Backoff` très court, sinon le test attend plusieurs secondes.
