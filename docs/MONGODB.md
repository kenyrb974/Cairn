# Protéger la base MongoDB

Tout ce que Cairn sait est dans sa base : comptes, réglages chiffrés, historique, livre des recettes. Cette page va du plus important au facultatif.
Rien n'est à refaire sur une installation qui marche : chaque étape ajoute une protection.

## 1. Un mot de passe, et pas de port ouvert

- Active le contrôle d'accès (`security.authorization: enabled`) et donne à Cairn son propre compte : voir [INSTALL.md](INSTALL.md). Le fichier Compose le fait déjà.
- Sans autre machine à servir, MongoDB n'écoute que `127.0.0.1`. Sinon, limite le port à Cairn avec le pare-feu.

Au démarrage, Cairn écrit dans ses journaux si MongoDB ne contrôle pas les mots de passe, ou si la connexion part vers une autre machine sans chiffrement.
Il ne juge pas un nom sans point (`mongo`, `m1`) : c'est souvent un conteneur voisin.

## 2. Le chiffrement entre deux machines

Donne à MongoDB un certificat à son nom (`net.tls.mode: requireTLS`), puis complète l'adresse de Cairn :

```
mongodb://cairn:...@base.exemple.fr:27017/cairn?authSource=cairn&tls=true&tlsCAFile=/etc/cairn/mongo-ca.pem
```

`tlsCAFile` ne sert que pour un certificat signé par toi. Cairn refuse un certificat qu'il ne peut pas vérifier. N'ajoute pas `tlsInsecure`.

## 3. Un historique et un livre que Cairn ne peut pas réécrire

Cairn ne modifie jamais une ligne de l'historique des actions ni du livre des recettes. Avec le compte habituel (`readWrite`), rien ne l'en empêche pourtant :
un défaut du programme, ou quelqu'un qui aurait volé son mot de passe, pourrait en effacer. `deploy/mongo-console.js` fait refuser ces écritures par MongoDB lui-même.

1. Démarre Cairn au moins une fois avec son compte habituel, puis [fais une sauvegarde](RESTORE.md).
2. Lance le script, en administrateur de la base :

   ```sh
   read -rsp 'Nouveau mot de passe de cairn_restore : ' CAIRN_RESTORE_MONGO_PASSWORD; export CAIRN_RESTORE_MONGO_PASSWORD
   mongosh "mongodb://root@localhost:27017/admin" deploy/mongo-console.js
   unset CAIRN_RESTORE_MONGO_PASSWORD
   ```

   Tapé ainsi, dans bash, le mot de passe ne reste pas dans l'historique du terminal. Ne l'écris pas dans la commande.

   Avec Docker Compose :

   ```sh
   docker compose -f deploy/compose.yaml up -d
   read -rsp 'Nouveau mot de passe de cairn_restore : ' CAIRN_RESTORE_MONGO_PASSWORD; export CAIRN_RESTORE_MONGO_PASSWORD
   docker compose -f deploy/compose.yaml cp deploy/mongo-console.js mongo:/tmp/mongo-console.js
   docker compose -f deploy/compose.yaml exec -e CAIRN_RESTORE_MONGO_PASSWORD mongo \
     sh -c 'mongosh "mongodb://root:$MONGO_INITDB_ROOT_PASSWORD@localhost/admin" /tmp/mongo-console.js'
   unset CAIRN_RESTORE_MONGO_PASSWORD
   ```

   `-e NOM` sans valeur, pour que le mot de passe n'apparaisse pas dans la liste des processus.
   La ligne `cp` compte : un conteneur déjà lancé garde l'ancien script quand une mise à jour remplace le fichier.

3. Redémarre Cairn. Le bas de la page **Historique des actions** dit alors « MongoDB refuse au compte de Cairn d'en changer une ligne ».

Le compte `cairn` garde son mot de passe et perd le droit de modifier, de supprimer, de vider et d'indexer ces deux collections (un index peut faire expirer des lignes).
Il garde tous ses droits sur les autres. Une autre base que `cairn` se donne avec `CAIRN_MONGO_DATABASE`.

**Restaurer** remplace toute la base, donc demande un autre compte, que le script crée : `cairn_restore`. Garde son mot de passe hors du serveur de Cairn, avec celui des sauvegardes.

```sh
read -rsp 'Adresse avec cairn_restore : ' CAIRN_MONGO_URI; export CAIRN_MONGO_URI   # mongodb://cairn_restore:...@127.0.0.1:27017/cairn?authSource=cairn
cairn selfbackup restore fichier.cairnbak
unset CAIRN_MONGO_URI
```

Avec le compte habituel, la restauration s'arrête avant de toucher à quoi que ce soit et le dit. Les sauvegardes et les essais de restauration marchent sans changement.

**Après une mise à jour de Cairn**, relance le script de la nouvelle version si Cairn dit qu'il lui manque des droits : elle peut avoir de nouvelles collections.
Si le message continue, la version a changé un index de ces deux collections : démarre-la une fois avec le compte `cairn_restore`.

**Revenir en arrière**, dans `mongosh` en administrateur :

```js
use cairn
db.updateUser("cairn", { roles: [{ role: "readWrite", db: "cairn" }] })
```

## 4. Un compte à part pour l'espace client

`cairn portal` a son propre compte, `cairn_portal`, qui ne lit ni les comptes de l'équipe, ni les réglages, ni la comptabilité : voir [PORTAL.md](PORTAL.md).

## Ce que cela ne couvre pas

- Le compte `cairn` peut toujours **ajouter** de fausses lignes. `cairn finance verify` contrôle la chaîne du livre ; l'historique n'a pas de chaîne.
- Il lit toute la base. Les secrets y sont chiffrés avec `cairn.key`, qui n'y est pas ; les noms, adresses et montants y sont en clair.
- L'administrateur de MongoDB, et `cairn_restore`, peuvent tout changer.
- Le compte de l'espace client peut lire les documents de tous les clients : MongoDB n'a pas de droit par document (D68).
- Le chiffrement des fichiers de MongoDB sur le disque n'est pas dans sa version gratuite : chiffre le disque de la machine.

Essayé avec MongoDB 8 : droits, sauvegarde, essai, restauration avec les deux comptes, et une connexion TLS avec un certificat fait pour l'essai.
