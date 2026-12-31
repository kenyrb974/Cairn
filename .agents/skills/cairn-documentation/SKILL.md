---
name: cairn-documentation
description: Écrire ou mettre à jour le README, les documents de docs/, les fichiers d'exemple, AGENTS.md et les skills de Cairn, en français et en anglais, sans doublon ni promesse non tenue.
---

# Documentation de Cairn

## Où écrire

| Contenu | Fichier |
|---|---|
| Présentation, démarrage | `README.md` **et** `README.en.md` |
| Console, rôles, commandes, tâches, API de l'équipe | `docs/CONSOLE.md`, et `README.en.md` en anglais |
| Alertes ; droits des clés | `docs/ALERTES.md` ; `docs/CONNECTEURS.md`, et `README.en.md` en anglais |
| Installation, sécurité en production | `docs/INSTALL.md` **et** `docs/INSTALL.en.md` |
| Conception, règles, décisions | `docs/DESIGN.md` |
| Avancement, limites connues | `docs/ROADMAP.md` |
| Extensions : usage, écriture, sécurité, événements | `docs/EXTENSIONS.md`, `docs/EXTENSION-SDK.md`, `docs/EXTENSION-SECURITY.md`, `docs/EVENTS.md` |
| Finance, sauvegardes des clients, sauvegarde de Cairn, page de statut, automatisations, espace client, distribution | `docs/FINANCE.md`, `docs/BACKUPS.md`, `docs/RESTORE.md`, `docs/STATUS.md`, `docs/AUTOMATIONS.md`, `docs/PORTAL.md`, `docs/DISTRIBUTION.md` |
| Message d'erreur, panne courante | `docs/DEPANNAGE.md` |
| Ce qui change pour l'utilisateur, à chaque lot | `CHANGELOG.md`, « Pas encore publié » |
| Configuration | `cairn.example.json`, `tasks.example.json`, `finance.example.json`, `deploy/cairn.env.example` |
| Règles communes aux agents | `AGENTS.md` |
| Savoir-faire d'un domaine | `.agents/skills/<nom>/SKILL.md` |

Chaque information a **un seul** endroit ; ailleurs, mets un lien. Les documents sans version anglaise restent en français.

## Règles

- Décris ce que le code fait aujourd'hui. Ce qui est prévu est marqué « prévu ». Le README annonce des objectifs qui ne sont pas tous
  codés : ne t'en sers pas comme preuve.
- Essaie chaque commande citée. Exemples avec `example.com`, `203.0.113.0/24` et des valeurs fictives ; aucun secret, aucune adresse réelle.
- Taux, seuils et règles fiscales : source officielle et date de vérification, comme dans `docs/FINANCE.md`.
- Une décision importante devient une entrée numérotée de `docs/DESIGN.md`, section 11 : choix, raison, conséquence. Ne réécris pas les anciennes ;
  indique laquelle est remplacée.
- Phrases courtes, tutoiement, un tableau seulement pour comparer.

## Avec un changement de code

- Option, commande ou droit : `docs/CONSOLE.md` ou `docs/CONNECTEURS.md`, `README.en.md`, et fichier d'exemple.
- Règle d'écart, route, format stocké : `docs/DESIGN.md`.
- Contrat, chemin ou piège cité par un skill : ce skill.

## Skills

`.agents/skills/` contient les originaux, lus directement par plusieurs agents (Codex, Gemini CLI, Copilot…). Claude Code lit `.claude/skills/` :
chaque skill y a un petit fichier de renvoi, plutôt qu'un lien symbolique que Windows ne crée pas toujours. `CLAUDE.md` importe `AGENTS.md`.

Pour ajouter ou modifier un skill :

1. `name` identique au dossier ; `description` qui dit **quand** l'utiliser, sur une ligne, 1024 caractères au plus.
2. Le minimum propre au domaine, moins de 120 lignes. Pas de copie d'un document : un chemin suffit.
3. Même en-tête dans `.claude/skills/<nom>/SKILL.md`, et une ligne dans le tableau d'`AGENTS.md`.
4. `go test ./internal/agentdocs` vérifie les en-têtes, les renvois l'existence des chemins cités, et les liens entre documents.
