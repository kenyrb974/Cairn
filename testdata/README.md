# Fixtures des tests de contrat

Une arborescence par système et par version d'API : `testdata/<système>/<version>/`.

## Provenance

Réponses réelles :

- `pterodactyl/v1/empty/` : panel Pterodactyl sans serveur ni nœud, capturé le
  24 décembre 2026 (`servers_page1.json` avec `per_page=1`). Rien à anonymiser.

Tous les autres fichiers ont été écrits à la main d'après le code source des panels
(transformers de Pterodactyl 1.x et `ServerData` de Pelican) ou la forme attendue des
API. Remplace-les par des réponses réelles **anonymisées** dès que possible : emails en `@example.com`,
IP dans `203.0.113.0/24` ou `198.51.100.0/24`, aucun jeton ni nom de domaine réel.
