# Cairn : guide pour les agents

Cairn est une console open source (Go, MongoDB, Apache 2.0) qui relie les outils d'un hébergeur sans les remplacer :
facturation (ClientXCMS, WHMCS), panels (Pterodactyl, Pelican), Proxmox, DNS (Cloudflare, OVHcloud, PowerDNS) et sauvegardes.
Il lit, compare, signale les écarts et, après confirmation, suspend ou réactive un service, redémarre un serveur ou copie un serveur sur un autre. Il tient aussi la comptabilité
et publie une page de statut. Un espace client à part (`cairn portal`) montre à chaque client ses propres services. Il lui permet aussi de redémarrer ses serveurs si l'hébergeur l'autorise.

## Avant de commencer

1. `git status` et `git log -5` : ne touche pas à des changements qui ne sont pas les tiens.
2. Charge **uniquement** les skills utiles à la tâche (tableau ci-dessous).
3. Cherche le symbole ou la route (`grep -rn`), puis lis les fichiers trouvés. N'ouvre pas des dossiers entiers.
4. Vérifie dans le code qu'une fonction existe : la documentation décrit aussi des choses prévues.

| Tâche | Skill |
|---|---|
| Première prise en main, lancer Cairn, utiliser la CLI ou l'API | `cairn-core` |
| Savoir où va un changement, modèle de données, stockage, ajouter une commande ou une règle d'écart | `cairn-architecture` |
| Relier un nouveau système, corriger un adaptateur existant | `cairn-adapter-development` |
| Écrire une extension, ou modifier le système d'extensions | `cairn-extension-development` |
| Comptes, rôles, jetons, secrets, formulaires, toute écriture vers un système | `cairn-security` |
| Lancer, écrire ou réparer des tests | `cairn-testing` |
| Page, menu, style, texte français et anglais de la console | `cairn-ui` |
| Espace client : pages, comptes, collaborateurs, isolation entre clients | `cairn-client-portal` |
| Route d'API, pour l'équipe ou pour les clients | `cairn-api` |
| README, docs, configuration d'exemple | `cairn-documentation` |
| CI, version, image Docker, binaires | `cairn-release` |

Chaque skill est dans `.agents/skills/<nom>/SKILL.md`. Si ton outil ne charge pas les skills tout seul, ouvre ce fichier.

## Règles à ne jamais enfreindre

- **Pas de système réel sans demande explicite.** Travaille avec les tests et la démo. Un `cairn.json` ou une variable `CAIRN_MONGO_URI`
  présents sur la machine désignent de vrais systèmes : même une commande en lecture seule les contacte.
- **Demande avant toute écriture réelle** : suspension, réactivation, redémarrage, transfert, réglages de la console, livre des recettes, comptes, jetons, envoi d'alertes,
  annonces publiques, tâches planifiées, installation ou approbation d'une extension. Ne retape jamais une confirmation à la place de la personne.
- **Aucun secret** dans le code, les tests, les journaux, les messages de commit ou tes réponses. N'ouvre pas `cairn.env.bat`,
  `deploy/cairn.env`, `cairn.key`, `portal.key` ni un autre fichier de secrets.
- **Pas de push, de tag, de publication ni de déploiement** sans accord explicite. Un tag `v*` publie une version.
- **Rien de propre à un hébergeur** : ni marque, ni produit, ni API privée, ni règle commerciale.
- **Ne dis pas qu'une chose marche sans l'avoir essayée.** Pas de fausse donnée présentée comme réelle, pas de bouton sans effet.

## Limites d'architecture

- Go et MongoDB. Neuf dépendances directes : le pilote MongoDB, isolé dans `internal/store/mongostore`, `golang.org/x/sys`,
  pour l'isolation des extensions, `golang.org/x/text`, les pilotes MySQL et PostgreSQL (`pgx`), isolés dans `internal/dbcopy`, pour copier les bases d'un serveur transféré,
  et `golang.org/x/crypto` avec `github.com/pkg/sftp`, isolés dans `internal/transfer/sftp.go`, pour lire un serveur par SFTP,
  `github.com/bougou/go-ipmi` dans `adapters/ipmi` et `github.com/gosnmp/gosnmp` dans `adapters/snmp`, pour lire le matériel.
  Préfère la bibliothèque standard ; toute nouvelle dépendance se justifie et se valide avant.
- Console rendue côté serveur. Un seul script, pour les suggestions de la recherche, et tout marche sans lui : **n'en ajoute pas**.
- Les réglages faits dans la console passent avant les fichiers, qui ne sont jamais modifiés (`internal/settings`).
- `Collect` ne fait que lire. Une source en panne n'arrête pas les autres.
- L'espace client n'importe ni la console, ni les actions, ni un adaptateur. Un client ne voit que ce que donne `internal/tenant`.
- Une extension est un programme isolé. Elle lit, et n'agit que sur ce qu'elle apporte (serveurs, services, DNS), sur ordre de Cairn ; pour le reste, elle peut proposer une action, que Cairn ne fait qu'avec l'accord d'une personne, ou permise d'avance par un administrateur : rien de ce qu'elle envoie n'est fiable, et sa panne n'arrête pas Cairn.
- Le journal d'audit et le livre des recettes sont en ajout seul.
- Les installations existantes doivent continuer à marcher : clés de `cairn.json`, routes, données MongoDB, codes d'écart.
- Améliore l'existant avant d'ajouter. Ne supprime pas une fonction sans accord.

## Vérifier un changement

```sh
go vet ./...
go test ./internal/drift              # d'abord le paquet modifié
go test ./...                         # puis tout, comme la CI
```

La CI vérifie aussi `gofmt` avec la version de Go de `go.mod` ; une version plus récente signale de faux écarts
(voir `cairn-testing`).

## Conventions

- Code, commentaires et noms en anglais. Textes de la console, documentation, commits et pull requests en français.
- Tout nouveau texte de la console a sa traduction anglaise.
- Montants en centimes entiers (`finance.Cents`), jamais en nombre à virgule.
- Décision technique importante : ajoute une entrée numérotée dans `docs/DESIGN.md`, section 11. Relis cette section avant de
  rouvrir un choix.

## Où regarder

| Sujet | Fichier |
|---|---|
| Console, rôles, commandes, tâches, API de l'équipe | `docs/CONSOLE.md` |
| Alertes et canaux | `docs/ALERTES.md` |
| Conception, règles, décisions | `docs/DESIGN.md` |
| Avancement, limites connues | `docs/ROADMAP.md` |
| Livre des recettes, cotisations | `docs/FINANCE.md` |
| Sauvegardes | `docs/BACKUPS.md` |
| Connecteurs : fonctions, niveau d'essai, droits des clés | `docs/CONNECTEURS.md` |
| Comptes et droits MongoDB | `docs/MONGODB.md` |
| Mise à jour et retour arrière | `docs/MISE-A-JOUR.md`, `internal/update` |
| Dépannage : messages, causes, remèdes | `docs/DEPANNAGE.md` |
| Sauvegarder et restaurer Cairn lui-même | `docs/RESTORE.md` |
| Deux Cairn sur une base, relais après une panne | `docs/HAUTE-DISPONIBILITE.md` |
| Recherche dans les logs, Loki | `docs/LOGS.md` |
| Page de statut, annonces, incidents | `docs/STATUS.md` |
| Disponibilité promise (SLA) | `docs/SLA.md` |
| Mesures des machines | `docs/PERFORMANCES.md` |
| Agent installé sur une machine | `docs/AGENT.md`, `internal/agent` |
| Séparation des conteneurs d'un node | `docs/NETGUARD.md`, `internal/netguard` |
| Automatisations | `docs/AUTOMATIONS.md` |
| Extensions | `docs/EXTENSIONS.md` |
| Espace client et son API | `docs/PORTAL.md` |
| Transfert d'un serveur à un autre | `docs/TRANSFERTS.md` |
| Procédures d'intervention | `docs/PROCEDURES.md` |
| Tickets de support | `docs/TICKETS.md` |
| Distribution personnalisée, apparence | `docs/DISTRIBUTION.md` |
| Assistant IA, masquage | `docs/ASSISTANT.md` |
| Rôles et permissions | `internal/store/perms.go` |
| Menu de la console | `internal/web/nav.go` |
| Mesures sur un grand parc, test de charge | `docs/CHARGE.md` |
| Installation et sécurité en production | `docs/INSTALL.md` |
| Modèle commun et interfaces | `internal/core/model.go` |
| Routes de la console | `internal/web/web.go` |
| Routes de l'API | `internal/web/apispec.go` |
| Lien entre configuration et adaptateurs | `internal/cli/collect.go` |
