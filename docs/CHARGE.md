# Combien de services Cairn supporte

Mesures faites avec un hébergeur inventé, lu par les vrais adaptateurs ClientXCMS et Pterodactyl, et une vraie MongoDB 8.
Tout tournait sur la même machine de 4 cœurs : Cairn, la base, les faux systèmes et les visiteurs.

| 10 000 services, 5 000 clients, 100 nodes, 60 000 paiements | Avant | Maintenant |
| --- | --- | --- |
| Tableau de bord | 639 ms | 84 ms |
| Fiche d'un client | 681 ms | 132 ms |
| Liste des services | 166 ms | 58 ms |
| Livre des recettes, relu et vérifié en entier | 1 388 ms | 856 ms |
| Pages par seconde, 10 personnes à la fois | 7,5 | 19 |
| 95 % des pages, 10 personnes à la fois | sous 3,1 s | sous 1,2 s |
| Lecture des sources, si chacune répond en 200 ms | environ 40 s (calculé) | 10,6 s |

Depuis, l'index de l'inventaire et les anomalies sont calculés une fois par lecture et non plus à chaque page. Même parc avec 60 000 paiements, mesuré le 31/12/2026 :

| Page | Avant | Maintenant |
| --- | --- | --- |
| Anomalies | 48 ms | 6 ms |
| Machines | 55 ms | 9 ms |
| Liste des serveurs | 65 ms | 22 ms |
| Liste des services | 66 ms | 26 ms |
| Tableau de bord | 97 ms | 65 ms |
| La moitié des pages, 10 personnes à la fois | sous 350 ms | sous 200 ms |
| Pages par seconde, 10 personnes à la fois | 18,3 | 24,5 |

Le livre des recettes reste à 860 ms à cette taille : il est relu dans la base et vérifié en entier à chaque ouverture, exprès, pour montrer une ligne modifiée.

L'espace client, avec un compte pour chacun des 5 000 clients : 2 à 5 ms par page, et 730 pages par seconde avec 10 clients à la fois. Il ne lit que le résumé du client.

La mémoire du processus de test, faux systèmes compris, est montée à 1,5 Go dans les deux cas.

## Ce qui est relu à chaque passage

Mesuré avec 10 000 services, 5 000 clients et 100 nodes de 500 ports, chaque système répondant en 200 ms :

| Lecture des sources | Demandes | Durée |
| --- | --- | --- |
| Avant | 751 | 15,7 s |
| Lecture complète | 351 | 10,6 s |
| Lecture de routine (tâche `inventory`) | 302 | 10,6 s |

- **Ports d'un node** : un node de plusieurs pages de ports ne coûte plus qu'une demande. Le panel donne leur nombre, et les serveurs disent lesquels sont pris.
- **Clients (ClientXCMS, WHMCS)** : une lecture de routine demande leur nombre et ne relit la liste que s'il a changé, si un service cite un client inconnu, ou après une heure.
  Un nom ou une adresse modifié peut donc mettre une heure à apparaître. Avec ClientXCMS, c'est immédiat pour un client qui a un service.
- **Services et serveurs** : toujours relus en entier. Rien dans ce que Cairn lit de ces systèmes ne dit lesquels ont changé, et en rater un cacherait une suspension.
- **Factures** : relues en entier par `finance_sync`, une fois par jour. S'arrêter aux plus récentes raterait une vieille facture payée en retard.

Le bouton d'actualisation, les commandes et les actions lisent toujours tout.

## Ce que chaque page demande à MongoDB

Chaque page demande quel est le dernier inventaire. Sans index adapté, MongoDB lisait tous les inventaires gardés pour les trier, et cela empirait avec l'âge de l'installation.
Mesuré avec 2 880 inventaires de 400 Ko (30 jours, un par quart d'heure, 1,15 Go), base déjà en mémoire :

| Trouver le dernier inventaire | Documents lus | Durée |
| --- | --- | --- |
| Avant | 2 880 | 135 à 200 ms |
| Maintenant | 0 (tout est dans l'index) | 1 à 2 ms |

L'index est créé au démarrage. La connexion d'un client par un fournisseur externe utilise aussi le sien, au lieu de lire tous les comptes.
Un test demande à MongoDB son plan pour ces deux recherches. Pour chercher les autres, les plans de 212 pages de la console et de tous les tests de la base ont été relus :
il ne reste que des listes courtes lues en entier (équipe, réglages, annonces, factures à payer).

## Refaire la mesure

Sur une base jetable seulement :

```sh
docker run -d --rm --name cairn-test-mongo -p 127.0.0.1:27018:27017 mongo:8
CAIRN_LOAD=5000 CAIRN_TEST_MONGO_URI=mongodb://127.0.0.1:27018 go test ./internal/cli -run TestLoad -v -timeout 30m
```

`CAIRN_LOAD` est le nombre de services. `CAIRN_LOAD_MONTHS` (12) règle les mois payés de chacun, `CAIRN_LOAD_USERS` (10) le nombre de personnes
qui cliquent en même temps, `CAIRN_LOAD_DELAY` (0) les millisecondes que met chaque système à répondre. `CAIRN_LOAD_PROFILE=cpu.prof`
enregistre ce qui occupe le processeur, à lire avec `go tool pprof`. Sans `CAIRN_LOAD`, ce test est ignoré.

## Limites

- Essayé avec de faux systèmes. Un vrai panel peut répondre plus lentement, ou refuser trop de demandes : Cairn attend alors le temps qu'il indique.
- Le premier import des paiements écrit une ligne à la fois, pour garder le livre enchaîné : 60 000 paiements ont pris 48 secondes le 02/01/2027, contre 75 avant sur la même machine. Les remboursements ne ralentissent plus cet import : en retrouver 1 000 parmi 20 000 factures prend moins d'un dixième de seconde, contre 8.
- Pas mesuré : les extensions, Proxmox, WHMCS et les sauvegardes à cette taille.
