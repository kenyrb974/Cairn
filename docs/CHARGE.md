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

La mémoire du processus de test, faux systèmes compris, est montée à 1,5 Go dans les deux cas.

## Refaire la mesure

Sur une base jetable seulement :

```sh
docker run -d --rm --name cairn-test-mongo -p 127.0.0.1:27018:27017 mongo:8
CAIRN_LOAD=5000 CAIRN_TEST_MONGO_URI=mongodb://127.0.0.1:27018 go test ./internal/cli -run TestLoad -v -timeout 30m
```

`CAIRN_LOAD` est le nombre de services. `CAIRN_LOAD_MONTHS` (12) règle les mois payés de chacun, `CAIRN_LOAD_USERS` (10) le nombre de personnes
qui cliquent en même temps, `CAIRN_LOAD_DELAY` (0) les millisecondes que met chaque système à répondre. Sans `CAIRN_LOAD`, ce test est ignoré.

## Limites

- Essayé avec de faux systèmes. Un vrai panel peut répondre plus lentement, ou refuser trop de demandes : Cairn attend alors le temps qu'il indique.
- Le premier import des paiements écrit une ligne à la fois, pour garder le livre enchaîné : 60 000 paiements ont pris 39 secondes.
- Pas mesuré : l'espace client, les extensions, Proxmox, WHMCS et les sauvegardes à cette taille.
