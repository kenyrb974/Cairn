# Procédures

Écrire une fois ce que l'équipe fait quand un problème arrive, puis le suivre étape par étape.
Dans la console : **Procédures**, juste sous Anomalies.

## Écrire une procédure

- Un titre, quand s'en servir, puis une étape par ligne (50 au plus).
- Une ligne peut finir par un lien : une page de Cairn (`/infra/serveurs`) ou une adresse https. Tout autre lien reste du simple texte.
- Coche les anomalies concernées : la procédure est alors proposée sur la page Anomalies.
- N'écris ni mot de passe ni clé : toute l'équipe peut lire.

Si deux personnes modifient la même procédure, la seconde est prévenue et garde son texte à l'écran.

## La suivre

« Commencer » ouvre un suivi. Pour chaque étape : **Fait** ou **Passer**, avec une note facultative. Cairn garde le nom et l'heure.
À la fin, indique si le problème est réglé et ce qu'il faut retenir. Un suivi terminé ne change plus.
Un suivi garde les étapes telles qu'elles étaient ce jour-là, même si la procédure est modifiée ou supprimée ensuite.

Une automatisation peut aussi ouvrir un suivi toute seule ([AUTOMATIONS.md](AUTOMATIONS.md)).

**Cairn ne fait aucune étape à ta place.** Un lien mène à la page où tu agis, avec sa confirmation habituelle.

## Droits

Permission `runbooks`. Écrire et suivre : administrateur, CEO, staff, technicien et l'ancien rôle infrastructure.
Lire seulement : les anciens rôles facturation et réseau. Le comptable n'y a pas accès.
La création, la modification, la suppression, le début et la fin d'un suivi par une personne sont dans l'historique des actions.

## Limites

Pas de rappel quand un suivi reste ouvert, pas d'accès par l'API, et la page montre les 50 derniers suivis.

## Dans le code

`internal/store/runbooks.go` (modèle et interface), `internal/web/runbooks.go` (pages), collections `runbooks` et `runbook_uses`.
