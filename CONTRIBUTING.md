# Contribuer à Cairn

Les contributions sont bienvenues, en français ou en anglais. Pour un changement important, ouvre d'abord une issue.
Faille de sécurité : pas d'issue publique ; utilise un [signalement privé](https://github.com/kenyrb974/cairn/security/advisories/new).

## Essayer sans aucun système réel

Il faut Go 1.26 ou plus récent.

```sh
CAIRN_WEB_DEMO=127.0.0.1:8099 go test ./internal/web -run TestDemoServe -timeout 0   # console avec des données fictives
go vet ./...
go test ./...
```

Les tests n'appellent aucun vrai système. Ceux du stockage demandent un MongoDB jetable, donné par `CAIRN_TEST_MONGO_URI` ; sans lui, ils sont sautés.

## Où aller

| Tu veux | Lis |
|---|---|
| Ajouter une fonction propre à ton hébergement | [EXTENSION-SDK.md](docs/EXTENSION-SDK.md) : une extension, sans toucher à Cairn |
| Changer le nom, le logo, les réglages de départ | [DISTRIBUTION.md](docs/DISTRIBUTION.md) |
| Relier un nouveau système | le skill [cairn-adapter-development](.agents/skills/cairn-adapter-development/SKILL.md) |
| Savoir où va un changement | le skill [cairn-architecture](.agents/skills/cairn-architecture/SKILL.md) |
| Comprendre un choix | [DESIGN.md](docs/DESIGN.md), section 11 |

Les skills sont écrits pour des agents, mais se lisent très bien. [AGENTS.md](AGENTS.md) les réunit, avec les règles du projet.

## Avant d'ouvrir une pull request

- Rien de propre à un hébergeur, aucun secret, aucune donnée réelle dans les tests.
- Code et commentaires en anglais ; textes de la console, documentation et commits en français. Chaque texte de la console a sa traduction anglaise :
  `go test ./internal/web` liste celles qui manquent.
- Un test pour le changement, et la documentation à jour dans la même pull request.
- Dis ce que tu as essayé pour de vrai, et ce qui n'est que simulé.
