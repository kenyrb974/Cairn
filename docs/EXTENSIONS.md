# Extensions

Une extension ajoute quelque chose à Cairn sans toucher à son code : une page, un bloc du tableau de bord,
une route d'API, une réaction à un événement, un travail régulier. C'est un programme à part, que Cairn lance, surveille et arrête.

- Écrire la tienne : [EXTENSION-SDK.md](EXTENSION-SDK.md)
- Les événements : [EVENTS.md](EVENTS.md)
- Ce qui la retient, et ce qui ne la retient pas : [EXTENSION-SECURITY.md](EXTENSION-SECURITY.md)

## Avant de commencer

- Linux 5.13 ou plus récent avec Landlock actif, et Cairn lancé par un compte ordinaire (pas root).
- MongoDB (section `store` de `cairn.json`).
- Un dossier où Cairn peut écrire. Par défaut `extensions`, à côté de `cairn.json` :

```json
"extensions": { "dir": "/var/lib/cairn/extensions" }
```

- `CAIRN_SECRET_KEY` ou un `cairn.key` accessible en écriture, pour les réglages secrets.
- `cairn web` en marche : c'est lui qui fait tourner les extensions. Un seul par base.

Docker et systemd : voir [INSTALL.md](INSTALL.md#extensions).

**Sous Windows** (10 ou plus récent), l'isolation passe par un AppContainer et le service du pare-feu Windows, qui doit tourner. Ne range ni `cairn.json` ni un secret
dans « Program Files », que Windows ouvre à toutes les applications. Python ou Node installés pour un seul compte : Cairn ajoute à leur dossier un droit de lecture pour les extensions ; installe-les de préférence pour tous les utilisateurs.
Essayé par les tests automatiques sur Windows Server 2025, pas encore sur un poste.

## Installer

Dans la console : Réglages, Extensions. Choisis une archive `.tar.gz` et sa signature `.sig`, ou un dépôt GitHub (privé : voir [Dépôts privés](#dépôts-privés)).
Avec la commande :

```sh
cairn extensions install exemple-1.0.0.tar.gz          # prend exemple-1.0.0.tar.gz.sig s'il existe
cairn extensions install github:proprietaire/depot      # dernière version publiée
cairn extensions install github:proprietaire/depot@v1.2.0
cairn extensions install github:proprietaire/depot@transfert/   # dépôt de plusieurs extensions : la dernière de celle-ci
```

Installer ne lance rien. Cairn vérifie l'archive, sa somme de contrôle, sa signature et sa compatibilité, puis montre ce que l'extension demande.
Elle démarre quand tu l'approuves, en entier ou pas du tout : `cairn extensions enable org.exemple.outil`.

Une extension sans signature est refusée, sauf si tu l'acceptes (`-allow-unsigned`, ou la case de la console).
Une signature prouve que deux versions viennent du même auteur ; pour savoir qui il est, compare l'empreinte affichée avec celle qu'il publie.

## Catalogues

Un catalogue est une liste d'extensions qu'un auteur ou un hébergeur publie à une adresse https publique ou dans un dépôt GitHub. Cairn n'en fournit aucun.
Dans la console : Réglages, Extensions, « Voir les catalogues ». Ajoute une adresse, puis clique sur « Lire les catalogues » : Cairn ne les lit jamais tout seul.

« Installer » prend la dernière version publiée sur GitHub et la **refuse si elle n'est pas signée par la clé du catalogue**.
Ensuite, rien ne change : l'extension reste éteinte jusqu'à ce que tu approuves ce qu'elle demande.

Pour publier le tien, mets ce fichier à une adresse https :

```json
{
  "schema": 1,
  "name": "Extensions d'exemple",
  "extensions": [
    {
      "id": "org.exemple.outil",
      "name": "Outil",
      "description": "Ce qu'elle fait, en une phrase.",
      "author": "Exemple",
      "repository": "proprietaire/depot",
      "key": "clé publique, la valeur « key » du fichier .sig"
    }
  ]
}
```

Si le dépôt contient plusieurs extensions, ajoute `"tag_prefix": "transfert/"` à chacune : Cairn ne regarde alors que les versions étiquetées `transfert/v1.2.0`,
à l'installation comme pour les mises à jour. Un Cairn plus ancien ignore ce champ et prend la dernière version du dépôt, refusée si ce n'est pas la bonne extension.

`cairn extensions validate catalogue.json` le vérifie. Limites : 500 extensions, 512 Ko, dépôts GitHub seulement.
Le catalogue lui-même n'est pas signé : qui contrôle son adresse choisit les clés. N'ajoute que ceux en qui tu as confiance.
Une extension privée peut aussi se livrer avec une [distribution](DISTRIBUTION.md#extensions-livrées).

### Dépôts privés

Pour installer et mettre à jour des extensions rangées dans des dépôts GitHub privés :

1. Sur GitHub, crée un jeton « fine-grained » limité à ces dépôts, avec le seul droit « Contents : Read-only » et une date de fin.
2. Dans la console : Réglages, Extensions, « Voir les catalogues », « Dépôts GitHub privés ». La commande `cairn extensions` s'en sert aussi.

Le catalogue peut lui-même être dans un dépôt privé. Son adresse s'écrit alors `github:proprietaire/depot/dossier/catalogue.json` ; Cairn lit la branche principale.

Le jeton est chiffré avec `cairn.key`, n'est plus jamais affiché et n'est envoyé qu'à `api.github.com`. Aucune extension ne le voit. Un seul jeton par installation.
La signature et l'approbation restent les mêmes que pour un dépôt public. Essayé par les tests automatiques, pas encore avec un vrai dépôt privé.

## Canaux

Une extension venue de GitHub peut publier des versions pas encore stables. Tu choisis lesquelles Cairn propose, extension par extension : dans sa page, « Versions proposées », ou avec `cairn extensions channel`.

| Canal | Propose | Numéro de version |
|---|---|---|
| `stable` (au départ) | les versions stables | `1.2.0` |
| `beta` | aussi les versions presque prêtes | `1.2.0-beta.1`, `1.2.0-rc.1` |
| `dev` | tout | `1.2.0-dev.3`, `1.2.0-alpha.1` |

Le canal n'installe rien et ne change pas les contrôles : signature, permissions, retour arrière. Revenir à `stable` garde la version installée jusqu'à une version stable plus récente ; pour revenir avant, `rollback`.
Pour une première installation en bêta, donne la version : `cairn extensions install github:proprietaire/depot@v1.2.0-beta.1`. Un catalogue installe la dernière version stable.

## Commandes

| Commande | Effet |
|---|---|
| `cairn extensions list` | extensions installées et leur état |
| `... info <id>` | version, état, isolation, ressources, signature |
| `... permissions <id>` | ce qu'elle peut faire, et ce qu'une mise à jour demande en plus |
| `... install <source>` | installe une archive ou une version publiée sur GitHub |
| `... enable <id>` | approuve et lance (demande de retaper l'identifiant) |
| `... disable <id>` | arrête ; réglages et données restent |
| `... restart <id>` | arrête et relance |
| `... revoke <id>` | retire l'accès tout de suite ; il faut approuver de nouveau |
| `... config <id> [clé=valeur]` | montre ou change les réglages ; `-secret clé` lit un secret sur l'entrée standard, `-forget clé` l'efface |
| `... run <id> [commande] [-- arguments]` | lance une commande apportée par l'extension, ou liste ses commandes |
| `... updates` | demande à GitHub s'il y a plus récent |
| `... update <id> [source]` | met à jour |
| `... channel <id> [stable\|beta\|dev]` | choisit les versions proposées ([canaux](#canaux)) |
| `... rollback <id>` | revient à la version précédente ; `-restore-data` remet aussi ses données |
| `... uninstall <id>` | efface programme, réglages, données et journal |
| `... logs <id>` | dernières lignes du journal |
| `... events <id>` | événements en attente et mis de côté ; `-retry` les renvoie, `-drop` les oublie |
| `... validate <chemin>` | vérifie un dossier, une archive ou un catalogue `.json`, sans rien installer |
| `... new <dossier>`, `... try <chemin>` | pour les auteurs : première extension prête à modifier, essai avec des données inventées ([guide](EXTENSION-SDK.md)) |
| `... keygen <fichier>`, `... pack <dossier>`, `... sign <archive>` | pour les auteurs : clé de signature, archive, signature d'une archive déjà faite |

Lance-les avec le même compte et le même environnement que `cairn web`. Chaque changement est écrit dans le journal d'audit.

## États

| État | Ce que ça veut dire |
|---|---|
| À approuver | installée, jamais lancée |
| Attend cairn web | approuvée, mais `cairn web` ne tourne pas |
| En marche | elle répond |
| Démarre, S'arrête, Mise à jour | en cours |
| Désactivée | arrêtée par quelqu'un, ou accès révoqué |
| Arrêtée après une panne | cinq pannes en dix minutes : Cairn ne la relance plus et envoie une alerte ; lis son journal, puis `restart` |
| Incompatible | cette version de Cairn ne sait pas la faire tourner |

Une extension en panne n'arrête ni Cairn ni les autres. Cairn la relance après 1 s, puis de moins en moins vite.

## Demandes à approuver

Une extension peut te proposer de suspendre ou réactiver un service, de redémarrer un serveur ou de le sauvegarder, si tu lui as donné ce droit. La page
« Demandes à approuver » apparaît dans le menu dès la première demande, pour ceux qui ont le droit de faire l'action. « Examiner » ouvre la page
habituelle de l'action, où tu confirmes toi-même (une sauvegarde s'approuve directement dans la liste) ; « Refuser » ferme la demande, que l'extension ne peut pas refaire avant 24 heures.
Une alerte part aussi, si un canal est réglé. Sans réponse, une demande se ferme après 7 jours.

## Relier un système que Cairn ne connaît pas

Une extension peut apporter des serveurs, des machines, des sauvegardes et des domaines, puis les mesurer, redémarrer les serveurs et s'occuper de leurs sauvegardes.
Relie un de ses serveurs à un service comme n'importe quel autre, sur la page du service, « Choisir le serveur à la main » : son client le voit alors dans son espace.
Une extension arrêtée n'agit plus et ne mesure plus. Révoquée ou désactivée, ses serveurs quittent l'inventaire.

Pour Docker, l'API donne la main sur toute la machine : ne l'ouvre qu'à Cairn, ou place devant un proxy qui ne laisse passer que `/info`, la lecture des conteneurs et leur redémarrage.

## Effacer un secret

La page de l'extension liste ses « Secrets enregistrés », même ceux dont la version installée ne se sert plus. Effacer relance l'extension sans lui.
Un secret obligatoire ne s'efface que si l'extension est désactivée. Annule-le aussi chez le fournisseur : les sauvegardes de Cairn faites avant le gardent, chiffré.

## Mettre à jour et revenir en arrière

Cairn ne cherche des mises à jour que si tu le demandes. La nouvelle version doit porter la même signature que l'ancienne.

1. Cairn copie les données de l'extension, puis lance la nouvelle version à l'essai pendant 30 secondes.
2. Si elle s'arrête ou ne répond pas, il remet l'ancienne version et ses données, et envoie une alerte.
3. Si elle demande plus de permissions, l'ancienne continue de tourner jusqu'à ton accord.

Une mise à jour est refusée si une extension active a besoin d'une autre version, ou si les deux sont incompatibles : le message dit laquelle mettre à jour ou désactiver d'abord.

Le retour en arrière à la main garde les données actuelles, sauf si tu demandes de remettre la copie :
ce que l'extension a noté depuis la mise à jour est alors perdu.

## API

Un jeton avec le droit `extensions` lit la liste (`GET /api/v1/extensions`) et l'état d'une extension.
`GET /api/v1/extensions/<id>/data/<chemin>` transmet la question à l'extension : le jeton doit aussi avoir les droits de lecture qu'elle utilise.

## Exemples

Dans [`examples/`](../examples) : `cairn-extension-example` montre tout, `cairn-extension-webhook` envoie les événements signés à une adresse,
`cairn-extension-docker` ajoute les conteneurs d'une machine Docker, les mesure et les redémarre,
`hello-python` tient en une page sans bibliothèque. `start.bat demo` installe le premier dans la console de démonstration.
