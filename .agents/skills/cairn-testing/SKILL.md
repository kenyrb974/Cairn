---
name: cairn-testing
description: Lancer, écrire et réparer les tests de Cairn. Commandes rapides, faux systèmes, MongoDB jetable, accès concurrents, format gofmt de la CI et tests qui échouent après une nouvelle page ou un nouveau texte.
---

# Tester Cairn

## Commandes

```sh
go test ./internal/drift -run D07       # une règle, un test
go test ./...                           # tout, sans aucun système réel
go vet ./...
go test -race ./internal/tasks          # si tu touches à des goroutines ou des verrous (demande un compilateur C)
```

`internal/web` est de loin le plus lent, surtout avec `-race` (plusieurs minutes) : cible un test avec `-run` pendant le travail.
La CI lance tout avec `-race` et une base MongoDB, puis `staticcheck`, `govulncheck` et une compilation Windows : commandes exactes dans
`.github/workflows/ci.yml`. Après un échec, relance seulement ce qui a échoué, puis la suite complète une fois à la fin.

**Format.** La CI utilise la version de Go de `go.mod`. Une version plus récente de `gofmt` signale à tort `internal/web/i18n_en.go`.
Vérifie avec la bonne :

```sh
"$(GOTOOLCHAIN=$(sed -n 's/^toolchain //p' go.mod) go env GOROOT)/bin/gofmt" -l .
```

## MongoDB

`internal/store/memory` suffit presque partout, mais cache des différences : précision des dates (milliseconde), index uniques, types BSON.
Pour tout changement dans `internal/store/mongostore`, les comptes ou la 2FA, teste sur une base **jetable**, migrations comprises :

```sh
docker run -d --rm --name cairn-test-mongo -p 127.0.0.1:27018:27017 mongo:8
CAIRN_TEST_MONGO_URI=mongodb://127.0.0.1:27018 go test ./internal/store/mongostore -count=1 -v
docker stop cairn-test-mongo
```

Sans cette variable, le test est **ignoré** : un « ok » ne prouve alors rien sur MongoDB. N'y mets jamais l'adresse d'une base réelle.

La copie des bases de données d'un serveur (`internal/dbcopy`) s'essaie de même, sur un MySQL, un MariaDB et un PostgreSQL jetables au mot de passe `essai`. Le test y crée et supprime des bases `s1_plugins` à `s6_plugins`, et `s1_pg` à `s3_pg` :

```sh
docker run -d --rm --name cairn-test-mysql -p 127.0.0.1:13308:3306 -e MYSQL_ROOT_PASSWORD=essai mysql:8
docker run -d --rm --name cairn-test-mariadb -p 127.0.0.1:13309:3306 -e MARIADB_ROOT_PASSWORD=essai mariadb:11
docker run -d --rm --name cairn-test-postgres -p 127.0.0.1:15432:5432 -e POSTGRES_PASSWORD=essai postgres:17
CAIRN_TEST_MYSQL=127.0.0.1:13308 CAIRN_TEST_MARIADB=127.0.0.1:13309 CAIRN_TEST_POSTGRES=127.0.0.1:15432 go test ./internal/dbcopy -count=1 -v
CAIRN_TEST_POWERDNS=http://127.0.0.1:18081 go test ./adapters/powerdns -run Live -count=1 -v   # image powerdns/pdns-auth-49, clé « essai »
CAIRN_TEST_PROMETHEUS=http://127.0.0.1:9090 go test ./adapters/prometheus -run Live -count=1 -v   # débit réseau après 5 min de mesures ; Mimir : adresse en /prometheus et CAIRN_TEST_PROMETHEUS_TENANT
CAIRN_TEST_AI=http://127.0.0.1:11434/v1 CAIRN_TEST_AI_MODEL=gemma3:4b go test ./internal/assistant -run Live -count=1 -v -timeout 9m   # Ollama jetable, jamais un service payant
CAIRN_TEST_REDFISH="127.0.0.1:8443 sha256:…" go test ./adapters/redfish -run Live -count=1 -v   # image dmtf/redfish-mockup-server avec -s --cert --key
CAIRN_TEST_PBS=https://localhost:8007 CAIRN_TEST_PBS_TOKEN=… CAIRN_TEST_PBS_CA=proxy.pem go test ./adapters/pbs -run Live -count=1 -v   # Proxmox Backup Server jetable
CAIRN_TEST_SMTP=mail.example.test:587 go test ./internal/mailer -run Live -count=1 -v   # Mailpit jetable ; CAIRN_TEST_SMTP_USER, CAIRN_TEST_SMTP_PASSWORD, SSL_CERT_FILE
CAIRN_TEST_HUGE_GB=20 go test ./internal/transfer -run Huge -count=1 -v -timeout 3h            # faux nodes : mémoire et durée d'une très grosse copie
```

Une page ou une lecture devient lente sur un grand parc : `TestLoad` la mesure avec des milliers de services inventés (`docs/CHARGE.md`).
L'inventaire rendu par `LatestInventory` est partagé entre les pages : ne modifie jamais un élément de ses listes.

## Outils disponibles

| Besoin | Où |
|---|---|
| Hébergeur fictif complet, horloge fixe | `demoServer`, `demoInventory` dans `internal/web/demo_test.go` |
| Console avec comptes et systèmes fictifs qui changent d'état | `liveServer`, `newFakeSources` dans `internal/web/actions_test.go` |
| Navigateur de test avec cookies et CSRF | type `browser`, même fichier |
| Faux compte Cloudflare | `fakeCloudflare` dans `internal/web/network_test.go` |
| CLI sans processus | `cli.Run` avec un `Env` rempli à la main |
| API externe | `httptest` et `testdata/` (réel ou écrit à la main : `testdata/README.md`) |

## Écrire

- Un bug : écris d'abord le test qui échoue.
- Horloge injectée (`Now`), pas de `time.Now` ni d'attente fixe dans une assertion.
- Teste le refus autant que la réussite : droit manquant, source en panne, confirmation fausse, journal injoignable.
- Une action refusée doit laisser les faux systèmes **inchangés** : vérifie leur état, pas seulement le message.
- Un texte ou un fichier venu d'ailleurs (archive, réponse d'un serveur, manifeste) a son test au hasard, `Fuzz…` dans `fuzz_test.go`. `go test ./...` ne rejoue que les exemples ; pour chercher : `go test ./internal/transfer -run xxx -fuzz '^FuzzArchive$' -fuzztime 30s -fuzzminimizetime 20x`. Ce qu'il trouve est gardé à côté du test, comme dans `internal/transfer/testdata/fuzz` : garde-le avec un nom parlant.
- Ne désactive pas et n'assouplis pas un test pour passer au vert.

## Échecs fréquents

| Test | Cause habituelle |
|---|---|
| `TestCatalogCoversTemplates`, `TestEnglishConsole` | texte français sans traduction (voir `cairn-ui`) |
| `TestRolesOnEveryPage` | permission d'une page ou d'un formulaire différente de celle attendue |
| `TestExampleConfigLoads` | `cairn.example.json` ne suit plus `internal/config/config.go` |
| `TestAPIEveryRoute` | une nouvelle route GET ne répond pas avec les données de démonstration |
| `TestPortalImports`, `TestCrossAccess` | l'espace client importe un paquet interdit, ou montre le service d'un autre client |
| `TestEnglish` | texte de l'espace client sans traduction dans `internal/portal/english.go` |
| `TestAgentDocs` | skill, copie `.claude` ou chemin cité à mettre à jour |

Annonce les vrais résultats, tests ignorés compris.
