---
name: cairn-release
description: Préparer une version de Cairn ou modifier la CI, les binaires, l'image Docker ou le déploiement. Un tag v* publie immédiatement, donc accord explicite requis avant tout tag ou push.
---

# CI et versions de Cairn

## Ce qui existe

| Fichier | Rôle |
|---|---|
| `.github/workflows/ci.yml` | sur `main` et les pull requests : `gofmt`, `go vet`, `go test -race` avec MongoDB (en quatre parties, réunies sous le nom `test`), `staticcheck`, `govulncheck`, compilation Windows, image sans publication |
| `.github/workflows/release.yml` | sur un tag `v*` : tests, binaires, SBOM, `SHA256SUMS`, signature par GitHub (`actions/attest`), version GitHub, image sur ghcr.io |
| `.github/build-release.sh` | fabrique dans `dist/` tout ce qu'une version publie, sans rien publier ; deux fabrications d'un même commit sont identiques (D180), et la CI en fait deux pour le vérifier : rien n'y dépend de l'heure ni de la machine |
| `THIRD-PARTY-LICENSES` | licences des dépendances, livrées avec les binaires et l'image ; un test dit comment le refaire après un changement de dépendance |
| `Dockerfile` | binaire statique, image distroless, utilisateur non root |
| `internal/distribution/scaffold.go` | modèle du `Dockerfile` des distributions : il part de l'image publiée, donc garde son nom et `/usr/local/bin/cairn` |
| `deploy/compose.yaml`, `deploy/systemd/cairn.service` | installation avec Docker ou systemd |

Cibles : Linux amd64 et arm64, Windows amd64. `CGO_ENABLED=0`. La version est posée par `-ldflags` dans la variable `Version` de `internal/cli/cli.go`.

La signature a tourné pour la v0.1.0. Sa vérification par `gh attestation verify` n'a pas encore été essayée.

## Danger

Pousser un tag `v*` **publie tout de suite** les binaires et l'image, étiquette `latest` comprise, sans étape d'approbation.
Un tag avec un tiret, comme `v0.2.0-beta.1`, publie une pré-version : même effet, mais `latest` et `cairn update apply` restent sur la version stable.
Ne crée et ne pousse un tag qu'après un accord explicite qui nomme le numéro de version.

## Préparer une version

1. `main` à jour et CI verte. Suite complète, format et test MongoDB : voir `cairn-testing`.
2. Fabrique tout sans rien publier : `.github/build-release.sh v0.0.0-essai`, puis regarde `dist/`.

3. Image locale : `docker build --build-arg VERSION=test -t cairn:test .` puis `docker run --rm cairn:test version`.
4. Mise à niveau : `internal/cli/upgrade_test.go` ouvre une sauvegarde faite par chaque version publiée (v0.1.0, v0.2.0-beta.1, v0.2.0-beta.2). Après chaque version publiée, ajoute une sauvegarde faite par elle, avec des données inventées et sous 200 Ko, sans changer les anciennes. Compatibilité : anciens `cairn.json`, `tasks.json` et `finance.json` acceptés, anciennes données migrées sans perte (retour arrière : un Cairn qui connaît les versions de schéma refuse une base plus récente, mais un Cairn
   d'avant ce mécanisme l'ouvre sans avertir ; prévois une sauvegarde avant la mise à jour), anciennes adresses redirigées.
5. Rédige les notes dans `docs/versions/<tag>.md`, que `release.yml` publie telles quelles : nouveautés, changements qui demandent une action, droits d'API en plus, limites connues. Pars de « Pas encore publié » dans `CHANGELOG.md`, qui devient la section de la version.
6. Présente le numéro SemVer proposé, les notes et les vrais résultats, puis **attends l'accord**.

## Modifier un workflow

- Les actions GitHub sont épinglées par empreinte de commit, avec la version en commentaire : garde cette forme.
- Garde `permissions: contents: read` par défaut et n'élargis que la tâche qui en a besoin.
- N'expose pas de secret à une pull request venue d'un fork : pas de `pull_request_target` qui exécute son code.
- La CI ne contacte aucun système réel et ne publie rien hors du tag.
- Un fichier d'exemple ajouté doit rejoindre l'archive de `build-release.sh` si l'utilisateur en a besoin.
