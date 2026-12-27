---
name: cairn-ui
description: Créer ou modifier une page, un menu, un formulaire, le style ou les textes de la console web de Cairn. Rendu serveur, sans nouveau JavaScript, thèmes clair et sombre, traduction anglaise obligatoire.
---

# Console web de Cairn

`html/template`, une seule feuille de style, aucune ressource externe. Le seul script, `internal/web/assets/static/suggest.js`, propose des
résultats de recherche et reste facultatif : **n'ajoute pas de JavaScript**. Filtres, tri et pages passent par l'URL.

## Ajouter une page

1. Gabarit dans `internal/web/assets/templates/` : `{{define "content"}}`. Prends `network.html` comme modèle ; réutilise `inc_parts.html` et `inc_tables.html`.
2. Fonction dans `internal/web` : `s.loadInventory`, puis `s.render(w, r, http.StatusOK, "nom", view{Title: …, Nav: …, Snapshot: …, Data: …})`.
   Une erreur passe par `s.fail`, un objet absent par `s.notFound`.
3. Route dans `internal/web/web.go`, sous `/facturation`, `/infra`, `/reseau` ou `/systeme`, avec `s.space` ou `s.writer` et une permission (voir `cairn-security`).
4. Entrée de menu dans la table `menu` de `internal/web/nav.go` : clé (celle de `Nav`), adresse, icône, nom, phrase d'explication sans jargon, permission.
   Range-la avec les pages du même sujet : elle devient un onglet. Une nouvelle ligne du menu (`single`) est réservée à un nouveau sujet. Ajoute aussi la clé à `MenuKeys` dans `internal/settings/menu.go`, dans le même ordre.
   Le menu et la phrase sous le titre en découlent : n'ajoute pas de lien à la main dans `layout.html`.
5. Anglais : voir plus bas.
6. Ajoute la page à `TestEveryPageRenders`, `TestEnglishConsole` et `TestRolesOnEveryPage`, puis à `TestEmptyStore` si elle marche sans données.

Fichier statique : lien avec `{{asset "nom"}}`. Une adresse publiée ne change pas sans redirection : `legacyPaths` dans `web.go`.

## Formulaires

`method="post"`, champ caché `csrf` rempli avec `.Viewer.CSRF`, route protégée par `s.writer`. Après succès, redirige (303) avec un message `flash`.
Une action sensible montre le plan et fait retaper l'identifiant : pars de `action.html`. N'affiche pas un bouton que le compte ne peut pas utiliser.

## Textes et traduction

Le français est la langue source ; l'anglais vient du catalogue `catalogEN` de `internal/web/i18n_en.go`. Une grande page
a son propre fichier, comme `internal/web/i18n_en_search.go`, versé dans `catalogEN` avec `maps.Copy`.

- La clé est le texte exact du gabarit ou de Go. Avec une valeur : `%s`, `%d`. Une phrase coupée par `{{…}}` a pour clé toute la phrase, actions comprises.
- Une fonction de gabarit qui rend un libellé français doit être dans la liste traduite de `funcsFor`, dans `internal/web/funcs.go`.
- Un nom saisi par une personne ou venu d'une source ne doit pas être traduit : affiche-le avec `{{print .Name}}`, car `{{.Name}}` passe par le catalogue.
- Écris des mots qu'un comptable ou un support comprend. Garde le tutoiement déjà utilisé.

## Style

Le style s'appelle « Granit » : compact et plat, surfaces séparées par le ton et non par des bordures, couleur réservée aux états et aux liens.
`internal/web/assets/static/cairn.css` commence par les variables : sombres par défaut, claires selon le réglage du système et à l'impression.

- Utilise ces variables (`--surface`, `--text`, `--muted`, `--ok`, `--warn`, `--bad`…), jamais une couleur en dur. Vérifie les deux thèmes.
- Cherche d'abord un composant : `card`, `kpis`, `table`, `badge`, `banner`, `btn`, `form-grid`, `empty`, `filters`.
- Polices embarquées dans `internal/web/assets/static/fonts` ; aucune police externe. Une distribution peut les remplacer : utilise les jetons `--font`, `--font-title`, `--font-figure`, `--font-num`, `--mono`, jamais un nom de police.
- Tout bouton a une icône de `internal/icons`, sauf les choix côte à côte. Deux lignes voisines sont séparées par `1px solid var(--line)`.
- Pas d'attribut `style` : la CSP le bloque.
- Chaque champ a un libellé (`sr-only` s'il est masqué), chaque tableau large un `table-wrap`. La couleur ne porte jamais seule une information.
- Prévois l'état vide (bouton « Ajouter » ou « Brancher », table dans `internal/web/manual.go`), l'erreur, le texte très long et le petit écran.

## Nom et apparence

Le nom, la couleur et le logo se règlent (`internal/brand`). Pour nommer le produit dans un titre ou une alerte, utilise `{{brandName}}` dans un
gabarit ou `Event.App` dans `internal/alert`, jamais « Cairn » en dur. Les phrases d'aide et la licence gardent « Cairn ».
L'accent change selon l'hébergeur : passe par `--accent` et ses variantes, jamais par une teinte fixe.
Les thèmes de l'espace client sont dans `internal/brand/themes.go` ; un nouveau jeton de surface dans `cairn.css` doit y être pris en compte.

## Page de statut publique

Gabarit à part : `internal/web/assets/public/status.html`, sans menu ni compte. Fonctionnement et règles : `docs/STATUS.md`.

## Espace client

Pages dans `internal/portal/pages.go` et `internal/portal/templates`, anglais dans `internal/portal/english.go`. Même feuille de style, aucun script hors de ceux de l'application mobile (`internal/portal/app`, D109).
Ce que Cairn ne mesure pas est annoncé comme tel, jamais simulé. Règles d'affichage : `docs/PORTAL.md`.

## Vérifier

Lance la démo (`cairn-core`) et regarde la page avec chaque rôle concerné, en français, en anglais (`/langue/en`), en clair, en sombre et à 400 px de large.
Puis `go test ./internal/web`. Si tu n'as pas pu voir le rendu, dis-le.
