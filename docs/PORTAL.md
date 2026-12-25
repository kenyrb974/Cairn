# Espace client et API client

L'espace client montre à chaque client ses propres services. Il tourne à part de la console, avec la commande `cairn portal` :
lui seul est exposé à internet, la console reste privée.

| | Console (`cairn web`) | Espace client (`cairn portal`) |
| --- | --- | --- |
| Pour qui | Ton équipe | Tes clients et leurs collaborateurs |
| Port par défaut | 127.0.0.1:8080 | 127.0.0.1:8081 |
| Jetons des panels et de la facturation | Oui | Non, il ne les lit pas |
| MongoDB | Compte `cairn` | Compte `cairn_portal`, droits réduits |
| Peut agir sur tes systèmes | Oui | Non, lecture seule |

## Mise en route

1. Démarre une fois la console de cette version : elle prépare la base.
2. Crée le compte MongoDB réduit, en administrateur de la base :

   ```sh
   CAIRN_PORTAL_MONGO_PASSWORD=... mongosh "mongodb://root@localhost:27017/admin" deploy/mongo-portal.js
   ```

3. Lance l'espace client avec ce compte. Il lit seulement la section `store` de `cairn.json` :

   ```sh
   export CAIRN_PORTAL_MONGO_URI='mongodb://cairn_portal:...@127.0.0.1:27017/cairn?authSource=cairn'
   cairn portal -listen 127.0.0.1:8081 -tls-proxy
   ```

   Sans fichier `cairn.json`, cette adresse suffit (base `cairn`).
   Sans `CAIRN_PORTAL_MONGO_URI`, il prend le compte de la console et le signale au démarrage : à éviter en production.
4. Mets un reverse proxy avec TLS devant lui, comme pour la console ([INSTALL.md](INSTALL.md#reverse-proxy-et-tls)), avec un autre nom,
   par exemple `clients.example.com` vers `127.0.0.1:8081`. Il doit transmettre `Host` et `X-Forwarded-For`.
   Pour tout garder sous un seul nom, avec la console sur `/admin` : [INSTALL.md](INSTALL.md#une-seule-adresse--espace-client-à-la-racine-console-sur-admin).
5. Dans la console, ouvre **Réglages > Espace client** : remplis l'adresse publique, puis coche « Ouvrir l'espace client ».
6. Sur la fiche d'un client, clique sur « Créer un accès » et envoie-lui le lien. Cairn n'envoie aucun e-mail lui-même.

Avec systemd : `deploy/systemd/cairn-portal.service`. Avec Docker Compose : remplis `CAIRN_PORTAL_MONGO_PASSWORD` dans `deploy/.env`, puis

```sh
docker compose -f deploy/compose.yaml up -d
docker compose -f deploy/compose.yaml exec mongo sh -c 'mongosh "mongodb://root:$MONGO_INITDB_ROOT_PASSWORD@localhost/admin" /mongo-portal.js'
docker compose -f deploy/compose.yaml --profile portal up -d
```

## Ce que voit un client

| Page | Contenu | Ce qui n'y est pas |
| --- | --- | --- |
| Mes services | État, échéance, formule, adresses publiques, noms de domaine | Machines, identifiants internes, adresses privées |
| Mes statistiques | Services actifs, échéances, nombre et taille des sauvegardes | Processeur, mémoire, disque, réseau, joueurs : Cairn ne les mesure pas, la page le dit |
| Mes sauvegardes | Liste, résultat, retard | Lieu de stockage ; ni restauration, ni téléchargement |
| Mes protections | Nom masqué derrière Cloudflare ou adresse visible, sauvegardes à jour | Attaques : Cairn ne les mesure pas, la page le dit |
| Mes collaborateurs | Inviter, limiter à des pages, des services ou une durée, retirer | Réservée au titulaire |
| Pages d'extensions | Ce qu'une extension approuvée prépare pour ce client | Réservées au titulaire ; rien si aucune extension n'en propose |
| Mes notifications | Suspension, échéance, sauvegarde en échec ou en retard, annonces publiques | Aucun e-mail |

## Apparence

Dans **Réglages > Espace client**, choisis un thème (Granit, Clarté, Forêt ou Arcade) et l'affichage de départ : comme l'appareil du
client, clair ou sombre. Chaque client peut en choisir un autre dans « Mon compte », pour son appareil.
Le nom, le logo et la couleur viennent de **Réglages > Configuration > Apparence** ([DISTRIBUTION.md](DISTRIBUTION.md)). La couleur est
ajustée aux fonds du thème pour rester lisible ; sans couleur choisie, chaque thème a la sienne.

## Pages ajoutées par des extensions

Une extension qui demande la permission `portal:page` ajoute une page au menu des titulaires. La console la prépare toutes les 15 minutes
environ, et après chaque nouvelle lecture de l'inventaire ; la date est en bas de la page.

- Pour chaque client, la console lance le programme une fois de plus, à part. Il ne reçoit que ce que ce client voit déjà et n'a accès ni à
  l'inventaire, ni à ses données enregistrées, ni aux alertes. Il s'arrête ensuite.
- L'espace client lit seulement la page enregistrée pour le client affiché. Il ne lance aucune extension et ne lui parle pas.
- Seuls les clients qui ont un accès ont une page. Un collaborateur n'en voit aucune : son accès peut être limité à certains services, la
  page ne l'est pas.
- Éteindre, révoquer ou désinstaller l'extension retire ses pages en quelques secondes. Une page qui n'a pas pu être refaite depuis 24 heures
  disparaît aussi. Les échecs sont dans le journal de l'extension.

## Mettre à jour un espace client déjà installé

1. Mets à jour la console et démarre-la une fois : elle prépare `portal_index`, ce que l'espace client lit de l'inventaire.
2. Mets à jour l'espace client.
3. Relance `deploy/mongo-portal.js` : le compte réduit reçoit la lecture de `portal_index` et de `portal_pages`, et perd celle des inventaires
   entiers.

Sans l'étape 3, l'espace client marche encore, mais son compte lit toujours l'inventaire de tous les clients. Les pages d'extensions
manquent alors si `portal_pages` n'était pas permis, et le journal de `cairn portal` le dit.

**Revenir en arrière** : une version plus ancienne a besoin de lire les inventaires. Relance le `deploy/mongo-portal.js` de cette version
avant de la démarrer. Aucune donnée n'est perdue.

## Isolation

- Le compte MongoDB de l'espace client ne lit pas l'inventaire. À chaque lecture, la console enregistre à part (`portal_index`) les services de
  chaque client, sans machine, adresse privée, lieu de stockage, tunnel ni adresse e-mail en clair. Ce document couvre tous les clients :
  la séparation entre eux est faite par le programme, comme ci-dessous.
- À chaque requête, le serveur relit le compte et l'accès dans la base, puis ne prépare que les services de ce client.
  Un retrait vaut dès la requête suivante. Un service d'un autre client répond comme un service qui n'existe pas (404).
- Un service appartient au client dont il porte le **numéro** dans la facturation. Un inventaire lu par un Cairn plus ancien n'a pas ce
  numéro : l'adresse e-mail sert alors, si un seul client l'a.
- Un service saisi à la main va au client choisi dans sa fiche, et à lui seul. Il apparaît, change ou disparaît dans l'espace client à la
  prochaine lecture de l'inventaire (toutes les 15 minutes par défaut). Les machines saisies à la main et les notes n'y sont jamais.
- Le serveur et les sauvegardes ne s'affichent que si le lien avec le service est sûr. Un lien « probable » n'est jamais montré.
- Un nom de domaine s'affiche si tu l'as rattaché à la main, s'il mène à l'adresse et au port du serveur, ou à une adresse que la
  facturation donne à ce seul service. Jamais d'après le nom du service, que le client choisit souvent lui-même.
- Un collaborateur n'a jamais plus que le titulaire, et perd son accès avec lui.
- Le journal d'audit reçoit les connexions et les changements, sous l'identifiant du compte (`client:…`).

## Connexion par un fournisseur externe

OpenID Connect uniquement (Google, Microsoft, Keycloak, Authentik…). Les services OAuth2 sans OpenID Connect, comme Discord ou GitHub,
ne sont pas pris en charge.

1. Chez le fournisseur, crée une application web avec l'adresse de retour `https://clients.example.com/connexion/externe/NOM/retour`.
2. Dans **Réglages > Espace client**, ajoute-le avec le même NOM, son adresse, l'identifiant et le secret. Cairn vérifie l'adresse avant d'enregistrer.

Une connexion externe s'ouvre par une invitation, ou se lie depuis « Mon compte ». L'option « Reconnaître les clients par leur adresse »
ouvre aussi l'accès sans invitation, si le fournisseur certifie l'adresse et si un seul client l'a. Une adresse identique ne suffit
jamais à entrer dans un compte qui existe déjà.

Les secrets sont chiffrés avec une clé propre à l'espace client : `portal.key` à côté de `cairn.json`, ou `CAIRN_PORTAL_KEY`
(`openssl rand -base64 32`). La console et l'espace client doivent avoir la même. `cairn.key` ne doit pas être donnée à l'espace client.

## API client

Le client crée ses jetons dans « Mon compte ». Lecture seule, un jeton par accès, 365 jours au plus.

```sh
curl -H "Authorization: Bearer cairnc_..." https://clients.example.com/api/v1/services
```

| Route | Droit |
| --- | --- |
| `GET /api/v1/services`, `GET /api/v1/services/{id}` | Services |
| `GET /api/v1/statistics` | Statistiques |
| `GET /api/v1/backups` | Sauvegardes |
| `GET /api/v1/protections` | Protections |
| `GET /api/v1/notifications` | Tous, limité à ce que le jeton ouvre. Sans `at` quand la date est inconnue |

Réponse : `{"data": …, "meta": {"collected_at", "partial", "unavailable"}}`. `unavailable` cite ce que Cairn ne mesure pas.
Erreur : `{"error": {"code", "message"}}`, avec 401, 403, 404, 405, 429 ou 503. Limite : 5 appels par seconde et par jeton, 30 d'un coup.

## Limites

- Pas de double authentification pour les mots de passe des clients. Un fournisseur externe peut l'imposer.
- Pas d'e-mail : ni invitation, ni notification, ni mot de passe oublié. Un nouveau mot de passe se donne depuis la fiche du client.
- Les sessions sont en mémoire : un redémarrage déconnecte les clients, et il faut un seul `cairn portal` par adresse publique.
- La connexion externe des clients et celle de l'équipe (INSTALL.md) se règlent à part, même chez un seul fournisseur.
- Les VPS (machines virtuelles) apparaissent comme services, sans leurs adresses ni leurs sauvegardes.
