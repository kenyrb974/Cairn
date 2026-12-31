# Cairn : continuer quand une machine tombe

Deux Cairn sur deux machines, reliés à la même base MongoDB. Un seul est **actif** : il fait les tâches, les alertes, les automatisations et les extensions.
L'autre est **en secours** : sa console répond, et il prend le relais si le premier s'arrête.

C'est utile seulement si la base survit aussi à la perte d'une machine. Avec une seule MongoDB, commence par des [sauvegardes essayées](RESTORE.md).

## Ce qu'il faut

1. **MongoDB en « replica set »** sur trois machines (ou deux et un arbitre léger). Mets toutes les adresses dans `CAIRN_MONGO_URI` :
   `mongodb://cairn:...@m1:27017,m2:27017,m3:27017/cairn?replicaSet=rs&authSource=cairn&w=majority`
   Garde `w=majority` : sans lui, une écriture toute récente peut disparaître au changement de machine.
2. **La même clé de chiffrement** sur les deux Cairn : la même variable `CAIRN_SECRET_KEY`, ou le même fichier `cairn.key`. Sinon le second ne peut pas ouvrir les jetons enregistrés.
   `CAIRN_PORTAL_KEY` est aussi la même partout.
3. **Les mêmes fichiers** `cairn.json` et `finance.json`, le même dossier d'extensions, et la même version de Cairn.
4. **Un dossier de sauvegardes propre à chaque machine.** Deux Cairn dans le même dossier supprimeraient chacun les fichiers de l'autre. Celui qui prend le relais commence avec un dossier vide.

5. **`-tls-proxy` sur les deux**, puisque le répartiteur ajoute le https. Leur port ne doit être joignable que par lui.

Les réglages faits dans la console, les comptes et les sessions sont dans la base : il n'y a rien d'autre à copier.

## Diriger les visiteurs

Deux adresses servent au répartiteur de charge :

| Adresse | Répond 200 quand |
|---|---|
| `/activez` | ce Cairn est l'actif |
| `/readyz` | ce Cairn répond et atteint sa base |

Envoie les visiteurs vers l'actif : les pages des extensions ne marchent que là. Pendant un relais, la console en secours suffit pour le reste. Exemple pour HAProxy :

```
frontend cairn
    bind :443 ssl crt /etc/haproxy/cairn.pem
    option forwardfor
    acl actif nbsrv(cairn_actif) gt 0
    use_backend cairn_actif if actif
    default_backend cairn_secours

backend cairn_actif
    option httpchk GET /activez
    server a 10.0.0.1:8080 check inter 1s fall 2
    server b 10.0.0.2:8080 check inter 1s fall 2

backend cairn_secours
    option httpchk GET /readyz
    server a 10.0.0.1:8080 check inter 1s fall 2
    server b 10.0.0.2:8080 check inter 1s fall 2
```

Garde `option forwardfor` : sans l'adresse du visiteur, Cairn les confond tous, et cinq mots de passe faux d'une seule personne bloquent la connexion de tout le monde.
Avec `inter 1s fall 2`, la console répond de nouveau environ 5 secondes après une coupure brutale, contre 15 sans.

Le répartiteur doit lui-même exister en double (Keepalived, ou celui de ton hébergeur), sinon c'est lui le point faible.

`cairn portal`, l'espace client, peut tourner en plusieurs exemplaires : ses sessions sont déjà dans la base.

## Ce qui se passe

| Événement | Effet |
|---|---|
| Arrêt normal de l'actif (mise à jour) | l'autre prend le relais en quelques secondes |
| Coupure brutale de l'actif | l'autre attend **2 minutes** sans signe de vie, puis prend le relais et envoie une alerte |
| Perte de la MongoDB principale | la console répond de nouveau quand les autres en ont élu une ; 8 secondes dans notre essai |
| Réglage changé sur l'un | appliqué sur l'autre en 15 secondes |

Personne n'est déconnecté. Les 2 minutes sont voulues : trop court, un réseau lent ferait travailler les deux à la fois, et un client pourrait être suspendu deux fois.
Une action coupée net est marquée « résultat inconnu » et n'est jamais refaite toute seule.

Pour mettre à jour sans coupure, commence par celui de secours : voir [MISE-A-JOUR.md](MISE-A-JOUR.md#deux-cairn-sur-une-base).

La page **Tâches automatiques** montre les Cairn reliés à la base et lequel est actif.

## Limites

- Un code de double authentification en cours de saisie est à recommencer si le visiteur change de Cairn.
- Essayé sur une seule machine, avec deux Cairn, trois MongoDB et HAProxy 3.4 dans des conteneurs, en tuant l'actif puis la base principale. Pas encore essayé entre de vraies machines.
