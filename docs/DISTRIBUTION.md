# Distribution personnalisée

Une distribution fait de Cairn **ta** version : ton nom, ton logo, ta couleur, les extensions que tu as choisies et tes réglages
par défaut. C'est un dossier posé à côté du Cairn public. Le code ne change pas, donc tu continues à recevoir les mises à jour.

## Seulement l'apparence : sans fichier

Ouvre **Réglages › Configuration › Apparence** (administrateurs). Le nom, la couleur et le logo changent tout de suite dans la console,
la page de statut et l'espace client. Le nom sert aussi dans les alertes et l'application de double authentification.

- Logo et icône : SVG ou PNG, 256 Ko et 2048 pixels au plus. Un second logo peut servir en thème sombre.
- La couleur est éclaircie ou foncée s'il le faut pour rester lisible. Les couleurs d'état (en ordre, à surveiller, en panne) ne changent pas.
- Le titre choisi dans les réglages de l'espace client passe avant ce nom.

Restent au nom de Cairn : les phrases d'aide, la licence et la version en bas du menu, et « Propulsé par Cairn ».

Le reste de cette page sert à refaire la même installation ailleurs, ou à livrer des extensions avec.

## Créer une distribution

- Depuis la console : **Apparence › Télécharger ma distribution**. Le fichier `.zip` contient l'apparence en cours, la langue, le fuseau,
  le menu, les thèmes et les liens de l'espace client, et les tâches automatiques. Il ne contient ni jeton, ni système, ni client, ni la suspension des impayés, ni les extensions.
- Ou en ligne de commande :

  ```sh
  cairn distribution init mon-cairn -name "Mon Hébergeur" -color "#2b59c3"
  cairn distribution check mon-cairn
  ```

Le dossier contient `distribution.json`, les images, un `Dockerfile` et un `LISEZMOI.md`. Garde-le dans un dépôt privé si tu ne veux pas
montrer tes choix. N'y mets jamais de secret : les jetons se saisissent dans la console ou passent par l'environnement.

## `distribution.json`

```json
{
  "distribution_version": 1,
  "id": "mon-hebergeur",
  "name": "Mon Hébergeur",
  "version": "1.0.0",
  "cairn": ">=0.3.0, <0.4.0",
  "brand": { "color": "#2b59c3", "logo": "logo.svg", "logo_dark": "logo-dark.svg", "icon": "icon.png" },
  "defaults": {
    "lang": "fr",
    "time_zone": "Europe/Paris",
    "tasks": { "inventory": { "schedule": "every 30m" } },
    "menu": { "hidden": ["logs", "cloudflare"], "links": [{ "label": "Boutique", "url": "https://boutique.example.com" }] }
  },
  "extensions": [
    { "id": "com.example.hello", "archive": "extensions/hello-1.0.0.tar.gz", "sha256": "…" }
  ]
}
```

| Champ | Rôle |
|---|---|
| `distribution_version` | Version de ce format : 1 |
| `id` | Nom court : minuscules, chiffres et tirets |
| `name` | Nom affiché à la place de « Cairn » |
| `version` | Version de ta distribution, par exemple `1.2.0` |
| `cairn` | Versions de Cairn acceptées. Facultatif, conseillé. `>=0.3.0` refuse la bêta de la 0.3.0 : pour l'accepter, écris `>=0.3.0-beta.1` |
| `brand` | Couleur, images et [polices](#les-polices) du dossier. Tout est facultatif |
| `defaults` | Langue (`fr` ou `en`), fuseau, tâches comme dans `tasks.example.json`, [menu](#le-menu), [espace client](#lespace-client), et `catalogues` : adresses de [catalogues d'extensions](EXTENSIONS.md#catalogues) |
| `extensions` | Archives livrées avec la distribution |

Un champ inconnu, une image refusée, un fichier hors du dossier ou une version de Cairn non prévue arrêtent Cairn au démarrage, avec
un message qui dit quoi corriger. Une version de développement de Cairn (`dev`) n'est pas comparée au champ `cairn`.

**Qui gagne ?** Pour chaque réglage : la console d'abord, puis les fichiers et les options de la commande, puis la distribution, puis Cairn.
Si un `tasks.json` existe, il remplace en entier les tâches de la distribution. `-refresh` remplace sa tâche `inventory`.
Avec des tâches livrées, c'est `cairn web` qui les lance : `cairn tasks serve` refuse de démarrer.

### Les polices

```json
"brand": {
  "fonts": {
    "title": [{ "file": "fonts/titres.woff2", "weight": "300 900" }],
    "text": [{ "file": "fonts/texte.woff2", "weight": "100 900" }],
    "mono": [{ "file": "fonts/mono.woff2", "weight": "100 900" }]
  }
}
```

`title` sert aux titres, au nom et aux grands chiffres ; `text` à tout le reste, boutons et tableaux compris ; `mono` aux adresses IP, aux commandes
et aux logs. Une famille absente garde la police de Cairn. La console, l'espace client et la page de statut les prennent toutes les trois.

- Fichiers WOFF2 seulement, 256 Ko au plus chacun, quatre par famille. `weight` : `"400"`, ou `"300 900"` pour une police variable.
- Vérifie que la licence de la police permet de la servir sur ton site et de la garder dans ton dépôt : certaines interdisent un dépôt public.
- Elles ne se règlent pas dans la console. Un Cairn plus ancien refuse le champ `fonts` : indique la version voulue dans `cairn`.

### Le menu

`menu.hidden` cache des pages que ton équipe n'utilise pas, `menu.links` ajoute jusqu'à dix raccourcis vers tes autres outils.
Un administrateur peut les changer dans **Configuration › Menu** ; son choix remplace alors en entier celui de la distribution, et il peut y revenir.

- Cacher n'interdit rien : la page répond toujours à qui en a le droit. Les droits se règlent dans **Équipe et rôles**.
- Le tableau de bord et la configuration ne se cachent pas. Un nom inconnu arrête Cairn au démarrage et le message donne la liste.
- Un Cairn plus ancien refuse le champ `menu` : indique la version voulue dans `cairn`.

### L'espace client

```json
"portal": {
  "theme": "arcade",
  "mode": "dark",
  "links": [{ "label": "Boutique", "url": "https://boutique.example.com" }]
}
```

`theme` : `granit`, `clarte`, `foret`, `arcade`, ou l'`id` d'un thème de `themes`. `themes` : [tes thèmes](PORTAL.md#ajouter-un-thème), écrits dans ce fichier. `mode` : `auto`, `light` ou `dark`. `links` : dix liens au plus, en `https://`, affichés dans le menu
des clients. Chacun est remplacé à part par ce qui est choisi dans **Réglages > Espace client**. Enregistrer cette page sans les changer
garde ceux de la distribution. Un Cairn plus ancien refuse le champ `portal`.

`letters` : tes textes pour les [e-mails aux clients](PORTAL.md#e-mails), chacun avec `kind`, `lang` (`fr` ou `en`), `subject` et `text`.
`kind` : `invite`, `reset`, `external`, `news` ou `signin`. Le plus simple est de les écrire dans la console, puis de télécharger la distribution
depuis **Configuration > Apparence** : elle les contient.

La console et l'espace client lisent tous les deux la distribution : donne `CAIRN_DISTRIBUTION` aux deux.

## Extensions livrées

1. Pose l'archive dans le dossier, avec sa signature à côté (`hello-1.0.0.tar.gz.sig`). Sans signature, ajoute `"allow_unsigned": true`.
2. Mets son empreinte dans `sha256` (`sha256sum extensions/hello-1.0.0.tar.gz`).
3. Lance `cairn distribution check` : il ouvre chaque archive et vérifie empreinte, signature et compatibilité.

`cairn web` les installe à son démarrage. Une nouvelle extension reste **éteinte** jusqu'à ce qu'un administrateur approuve ses permissions
dans la console. Une version plus récente remplace l'ancienne ; si elle demande de nouvelles permissions, elle attend aussi l'approbation.
Une version plus ancienne que celle en place, ou d'où tu es revenu en arrière, n'est pas réinstallée. Un échec est noté dans le
journal du programme et n'empêche pas Cairn de démarrer.

Retirer l'extension de la distribution ne la désinstalle pas. À l'inverse, une extension désinstallée dans la console mais encore livrée revient,
éteinte, au démarrage suivant. Les conditions pour lancer une extension sont dans [INSTALL.md](INSTALL.md#extensions).

L'image de Cairn ne contient ni Python ni Node.js : une extension écrite dans ces langages demande d'ajouter l'interpréteur à ton image.

## Utiliser avec Docker

Le `Dockerfile` du dossier part de l'image de Cairn et y ajoute la distribution. La construction échoue si quelque chose ne convient pas.

```sh
docker build -t mon-hebergeur mon-cairn
```

La ligne `ARG CAIRN_IMAGE` choisit la version de Cairn. Tant qu'aucune version n'est publiée, construis d'abord l'image de base dans
le dépôt de Cairn : `docker build -t cairn:dev .`

Avec Compose, écris `deploy/compose.override.yaml` :

```yaml
services:
  cairn: { image: mon-hebergeur }
  portal: { image: mon-hebergeur }
```

puis lance sans reconstruire le Cairn public :

```sh
docker compose -f deploy/compose.yaml -f deploy/compose.override.yaml up -d --no-build
```

## Utiliser avec systemd ou sans Docker

Copie le dossier sur le serveur, lisible par les comptes de Cairn et modifiable par root seul, puis ajoute son chemin à
`/etc/cairn/cairn.env`, et à `/etc/cairn-portal/cairn-portal.env` si tu ouvres l'espace client :

```sh
CAIRN_DISTRIBUTION=/usr/share/cairn/distribution
```

Redémarre ensuite les deux services. L'unité fournie lance `cairn web` avec ses propres options : elles passent avant la distribution.

## Mettre à jour

- **Cairn** : change la version dans la ligne `ARG` (ou remplace le binaire), élargis le champ `cairn`, relance `cairn distribution check`,
  puis essaie sur une installation de test avant la production.
- **Ta distribution** : change `version`, reconstruis l'image ou recopie le dossier, puis redémarre.
- **Revenir en arrière** : reprends l'image ou le dossier d'avant. Une extension déjà mise à jour ne recule pas toute seule :
  utilise le retour arrière de sa page. Pour Cairn lui-même, vois d'abord ses notes de version.

## Licence

Cairn est sous Apache 2.0 : tu peux distribuer ta version, même en gardant ton dossier privé. Si tu redistribues l'image ou le binaire,
garde les fichiers `LICENSE` et `NOTICE` ; dans l'image, ils sont dans `/usr/share/doc/cairn/`.

## Limites

- Dans la console, une seule couleur se règle. Dans l'espace client, un thème change aussi les fonds et les coins : ni police, ni mise en page.
- Le téléchargement depuis la console n'ajoute pas les extensions : pose leurs archives à la main.
- Les systèmes branchés, les finances et les comptes ne font pas partie d'une distribution : ils se règlent sur chaque installation.
