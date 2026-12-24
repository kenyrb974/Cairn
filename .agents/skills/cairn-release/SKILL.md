---
name: cairn-release
description: Préparer une version de Cairn ou modifier la CI, les binaires, l'image Docker ou le déploiement. Un tag v* publie immédiatement, donc accord explicite requis avant tout tag ou push.
---

# CI et versions de Cairn

## Ce qui existe

| Fichier | Rôle |
|---|---|
| `.github/workflows/ci.yml` | sur `main` et les pull requests : `gofmt`, `go vet`, `go test -race` avec MongoDB, `staticcheck`, `govulncheck`, compilation Windows, image sans publication |
| `.github/workflows/release.yml` | sur un tag `v*` : tests, binaires, `SHA256SUMS`, version GitHub, image sur ghcr.io |
| `Dockerfile` | binaire statique, image distroless, utilisateur non root |
| `internal/distribution/scaffold.go` | modèle du `Dockerfile` des distributions : il part de l'image publiée, donc garde son nom et `/usr/local/bin/cairn` |
| `deploy/compose.yaml`, `deploy/systemd/cairn.service` | installation avec Docker ou systemd |

Cibles : Linux amd64 et arm64, Windows amd64. `CGO_ENABLED=0`. La version est posée par `-ldflags` dans la variable `Version` de `internal/cli/cli.go`.

**Absents aujourd'hui** : SBOM, signature, exécution des tests sous Windows. Ne les annonce pas.

## Danger

Pousser un tag `v*` **publie tout de suite** les binaires et l'image, étiquette `latest` comprise, sans étape d'approbation.
Ne crée et ne pousse un tag qu'après un accord explicite qui nomme le numéro de version.

## Préparer une version

1. `main` à jour et CI verte. Suite complète, format et test MongoDB : voir `cairn-testing`.
2. Compile les cibles sans rien publier :

   ```sh
   for t in linux/amd64 linux/arm64 windows/amd64; do
     CGO_ENABLED=0 GOOS=${t%/*} GOARCH=${t#*/} go build -trimpath -o /dev/null ./cmd/cairn || break
   done
   ```

3. Image locale : `docker build --build-arg VERSION=test -t cairn:test .` puis `docker run --rm cairn:test version`.
4. Compatibilité : anciens `cairn.json`, `tasks.json` et `finance.json` acceptés, anciennes données migrées sans perte (retour arrière : un Cairn qui connaît les versions de schéma refuse une base plus récente, mais un Cairn
   d'avant ce mécanisme l'ouvre sans avertir ; prévois une sauvegarde avant la mise à jour), anciennes adresses redirigées.
5. Rédige les notes : nouveautés, changements qui demandent une action, droits d'API en plus, limites connues.
6. Présente le numéro SemVer proposé, les notes et les vrais résultats, puis **attends l'accord**.

## Modifier un workflow

- Les actions GitHub sont épinglées par empreinte de commit, avec la version en commentaire : garde cette forme.
- Garde `permissions: contents: read` par défaut et n'élargis que la tâche qui en a besoin.
- N'expose pas de secret à une pull request venue d'un fork : pas de `pull_request_target` qui exécute son code.
- La CI ne contacte aucun système réel et ne publie rien hors du tag.
- Un fichier d'exemple ajouté doit rejoindre l'archive de `release.yml` si l'utilisateur en a besoin.
