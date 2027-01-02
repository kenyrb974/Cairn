# Transférer un serveur

Copier les fichiers d'un serveur de jeu sur un autre, d'un node ou d'un panel à l'autre, sans jamais modifier le serveur de départ.
Dans la console : **Serveurs des clients › Transferts**, ou « Copier sur un autre serveur » sur la fiche d'un serveur. Il faut le droit d'agir sur l'infrastructure.

## Avant

- Crée le serveur de destination sur son panel, avec le même type de jeu et la même version. Laisse-le **éteint**. Sur le même panel, Cairn peut aussi [le faire créer](#cloner-ou-copier-dans-un-nouveau-serveur).
- Ajoute la **clé client** d'un administrateur dans la configuration de chaque panel (la même que pour redémarrer).
- Il faut pouvoir garder une sauvegarde de plus au départ et deux à l'arrivée. Pterodactyl en accepte souvent deux par serveur toutes les dix minutes.
- Cairn doit joindre les nodes eux-mêmes, pas seulement le panel : les fichiers passent par lui. Il lui faut jusqu'à 576 Mo libres dans son dossier temporaire, par copie en cours, et il le vérifie.
- Avec Docker Compose, ce dossier est le volume `cairn-state`. Sur une installation faite jusqu'à la v0.2.0-beta.1, ajoute `TMPDIR: /var/lib/cairn` sous `environment` du service `cairn`,
  comme dans [`deploy/compose.yaml`](../deploy/compose.yaml), puis relance `up -d` : sans cela, une copie échoue avec « read-only file system ».
- Pour une copie exacte, arrête aussi le serveur de départ. **Il y a donc une coupure** : Cairn ne déplace pas un serveur allumé.

## Ce que Cairn fait

1. Il vérifie l'état des deux serveurs, la place et les sauvegardes possibles.
2. Il fait sauvegarder les deux serveurs par leur panel. Le fichier `.pteroignore` ou `.pelicanignore` n'est pas appliqué : tout est copié.
3. Il envoie les fichiers absents ou différents, par morceaux que le node accepte. À l'arrivée, un fichier de même nom est remplacé, les autres restent, sauf si tu demandes de les [retirer](#serveur-darrivée-qui-a-déjà-servi).
4. Il relit l'arrivée et compare l'empreinte de chaque fichier. Ce qui diffère est renvoyé une fois.
5. Tu essaies le serveur, puis tu décides : **garder**, ou **revenir en arrière**, ce qui remet la destination comme avant.

Une copie coupée se reprend depuis la page **Opérations** : les sauvegardes déjà faites servent encore.
Les sauvegardes de travail sont supprimées à la fin. Celle de la destination d'avant la copie reste sur le panel.

Pendant la copie, la page donne le temps qui reste, estimé sur la vitesse mesurée depuis son début. Rien n'est affiché les dix premières secondes.
Une alerte part quand la copie attend ta décision, avec son bilan : fichiers, taille envoyée, bases, durée (événement `transfer`). Pour suivre aussi son début, son avancement et sa fin, coche « Avancement des copies de serveurs » sur un canal (événement `progress`, voir [ALERTES.md](ALERTES.md)).
Une version plus ancienne de Cairn ne connaît pas ces événements : décoche-les sur tes canaux avant d'y revenir.

## Serveur d'arrivée qui a déjà servi

S'il a déjà tourné, il a son propre monde. Un jeu lit tous les fichiers d'un dossier : des morceaux de l'ancien monde absents du départ se mélangent alors au nouveau.

- Le formulaire regarde l'arrivée et prévient si elle n'est pas vide, avec les noms de ce qu'elle contient. Pour un import ou une restauration, l'avertissement est toujours là.
- **« Retirer d'abord du serveur de destination ce que le départ n'a pas »** : jamais coché d'avance. Cairn sauvegarde la destination, supprime ces fichiers, puis copie. Ce que tu laisses de côté reste. À la fin, il vérifie qu'aucun ancien fichier n'est revenu.
- Revenir en arrière remet tout, anciens fichiers compris.
- Une copie relancée plus de dix minutes après, sans avoir encore rien écrit, sauvegarde de nouveau la destination : ce qui y a été fait entre-temps est gardé.
- Si des fichiers sont restés, la page le dit avant que tu décides de garder la copie.

La taille d'un serveur vient du panel, qui ne la mesure pas tout de suite, surtout s'il est éteint. En dessous de 1 Mo, Cairn dit qu'elle n'est pas encore mesurée. La vraie taille est celle du bilan.

## Choisir, limiter, partir plus tard

Dans le formulaire, sous « Laisser des fichiers de côté… » :

- **Fichiers à ne pas copier** : un par ligne. `logs` ou `*.log` sont cherchés partout, `plugins/dynmap/web` part de la racine du serveur, `/cache` ne vise que la racine. À l'arrivée, ce qui porte ces noms ne change pas.
- **Vitesse maximale** : elle vaut pour ce que Cairn lit et envoie, comparaison comprise. À 10 Mo/s, 1 Go demande plusieurs minutes : il est lu, envoyé, puis relu.
  Elle ne freine pas les sauvegardes que font les panels.
- **Départ** : jusqu'à 60 jours d'avance. Les deux serveurs sont vérifiés de nouveau à ce moment-là, et celui de destination doit être arrêté. D'ici là, annule depuis l'opération. Si le départ échoue, une alerte part comme pour toute copie.
  Une version plus ancienne de Cairn ne connaît pas l'heure prévue : si tu y reviens, la copie part tout de suite.

Une fois la copie vérifiée, un **bilan** reste sur la page du transfert : fichiers et taille à copier, envoyés, renvoyés, gardés, laissés de côté, bases de données copiées ou à copier toi-même.

## Variables de démarrage et tâches planifiées

Au moment de confirmer, Cairn montre les variables qui diffèrent et les tâches planifiées du serveur de départ : tu coches ce qu'il doit reprendre.

- Seul le **nom** des variables est affiché, une valeur peut être un mot de passe. Les ports et les adresses ne sont pas cochés d'avance.
- Une variable que le panel réserve à son administration est signalée : change-la toi-même. Une variable cachée aux utilisateurs n'est pas visible par Cairn, donc pas signalée.
- Les tâches arrivent **en pause**, pour que deux serveurs ne fassent pas le même travail. Garder la copie active celles qui l'étaient au départ. Mets alors en pause celles de l'ancien serveur, que Cairn ne touche pas.
- Une tâche déjà présente à l'arrivée n'est pas créée deux fois.
- Pterodactyl et Pelican ne créent que deux tâches planifiées par minute et par serveur : au-delà, Cairn attend. Dix tâches prennent environ cinq minutes.
- Revenir en arrière remet les anciennes valeurs, gardées chiffrées avec `cairn.key` jusqu'à ta décision, et supprime les tâches ajoutées.
- Ce que le panel refuse n'arrête pas la copie : la page le liste sous « À refaire à la main ».

La clé client doit pouvoir lire et changer le démarrage et les tâches des deux serveurs. Sans `cairn.key`, seuls les fichiers sont copiés.
Pour un import depuis un autre panel, deux cases reprennent toutes les variables sauf les ports et les adresses, et toutes les tâches.

## Bases de données MySQL et MariaDB

Cairn montre les bases que le panel a créées pour le serveur de départ, et essaie d'entrer dans chacune avec le compte que donne le panel. Tu coches celles à copier.

**Il faut que la machine de Cairn puisse joindre les serveurs MySQL ou MariaDB**, au départ comme à l'arrivée, à l'adresse que montre le panel. Souvent ils n'écoutent que sur la machine du node : la case est alors grisée, avec la raison. Deux choses à regarder :

- l'hôte de base de données du panel doit avoir une adresse que Cairn joint, pas `127.0.0.1` ;
- la base doit accepter les connexions depuis la machine de Cairn (« Connexions depuis » dans le panel). Cairn reprend cette valeur telle quelle pour la nouvelle base.

Pour chaque base cochée, Cairn en fait créer une nouvelle par le panel, copie tables, vues, déclencheurs, fonctions, procédures et événements, puis **relit chaque ligne des deux côtés et compare**. Une base déjà là n'est jamais touchée, celles de départ sont seulement lues.

- La nouvelle base a un autre nom (`s12_…`), un autre compte et un autre mot de passe. La page du transfert donne le nom et l'adresse ; écris-les dans les réglages des plugins avant de démarrer le serveur.
- La base est lue telle qu'elle était au début de sa copie. Ce qu'un serveur allumé y écrit ensuite manque : arrête-le pour une copie exacte. Une table MyISAM ou Aria n'a pas cette garantie.
- Une base qui ne passe pas est retirée de l'arrivée et listée sous « À refaire à la main ». Les autres continuent. Une procédure dont le compte n'a pas le droit de lire le contenu y est aussi.
- Pterodactyl et Pelican ne créent que deux bases par minute et par serveur : au-delà, Cairn attend.
- Revenir en arrière supprime les bases que la copie a créées, et rien d'autre. Si deux panels partagent un serveur MySQL, une base du même nom peut déjà s'y trouver : le panel la rend sans le dire. Cairn regarde donc si elle est vide avant d'écrire ; sinon il n'y touche pas, ne la supprime pas et le signale.
- Si Cairn est coupé en pleine copie, la reprise supprime la base inachevée et la refait.
- La vitesse maximale vaut aussi pour la lecture des bases.
- MySQL et MariaDB n'ont pas tous les mêmes règles de classement des textes. Celle que l'arrivée ne connaît pas est remplacée par la plus proche, et la page le dit.

## Base PostgreSQL

Dans le formulaire d'une copie ou d'un import, sous « Copier une base PostgreSQL ». Aucun panel relié à Cairn n'en crée : tu prépares la base d'arrivée, **vide**, avec un compte qui en est propriétaire, et tu donnes les deux accès (`postgres://compte@serveur:5432/base`). Une base par transfert.

- Cairn copie schémas, types, séquences, tables, clés, index, vues, fonctions et déclencheurs, puis relit et compare chaque ligne. Tout se fait en une seule fois : si la copie échoue ou est coupée, la base d'arrivée reste vide.
- Il refuse un compte d'arrivée administrateur du serveur : ce que contient la base de départ pourrait alors en sortir.
- Il faut PostgreSQL 12 ou plus récent des deux côtés. Une extension PostgreSQL absente à l'arrivée est listée, et la copie échoue si une table en a besoin.
- Une table découpée en partitions, ou qui hérite d'une autre, arrête la copie de la base. Agrégats, opérateurs, règles, accès par ligne et objets volumineux sont listés « À refaire à la main ». Les droits donnés à d'autres comptes et les commentaires ne sont pas repris.
- Les mots de passe sont chiffrés et effacés à ta décision. Au départ d'un import, l'adresse doit être publique ; celle d'arrivée peut être sur ton réseau.
- Revenir en arrière **ne vide pas** cette base : Cairn ne l'a pas créée. La page te le rappelle.
- Un client peut décrire sa base dans sa demande d'import ; tu donnes alors seulement la base d'arrivée.

## Relier le service

Une fois la copie gardée, Cairn propose de relier au nouveau serveur le service qui était sur l'ancien, ou celui pour lequel le client a demandé l'import.
C'est le même lien que sur la fiche du service. Il faut le droit de changer les réglages. Rien ne change dans la facturation.

## Plusieurs copies en même temps

Deux copies avancent ensemble. Le nombre se règle de 1 à 5 en bas de la page **Opérations** (droit de changer les réglages) ; il compte aussi les exports et les retours en arrière. Les autres attendent leur tour, un retour en arrière passe devant.

Un serveur ne sert qu'à une opération à la fois. Pendant une copie ou un export, Cairn refuse de le suspendre ou de le redémarrer, dans la console comme par l'API, et la suspension automatique des impayés le laisse pour son passage suivant. Cairn ne peut pas empêcher ce qui se fait directement dans le panel.

Si Cairn est tué net, ses serveurs restent réservés deux minutes au plus.

## Cloner, ou copier dans un nouveau serveur

« Cloner… » sur la fiche d'un serveur, ou « copie dans un nouveau serveur » dans le formulaire de copie. Cela sert à changer de machine, à préparer un environnement d'essai, ou à garder un double.

Cairn fait créer le serveur par le panel, attend son installation, puis copie comme d'habitude. Tu choisis son nom, sa machine, sa mémoire, son disque et son processeur.

- **Même panel, même client, même type de jeu.** La commande de démarrage, l'image et toutes les variables sont reprises, même celles réservées à l'administration.
- **Les ports changent** : Cairn prend les premiers ports libres de la machine, autant qu'au départ, sur la même adresse IP si possible. Une variable qui contient un port du départ reçoit celui qui le remplace. Un port écrit dans un fichier est à changer toi-même ; la page donne l'ancien et le nouveau.
- Cairn refuse si la machine n'a plus assez de mémoire, de disque ou de ports à donner.
- Le nouveau serveur peut garder au moins deux sauvegardes, la copie en a besoin.
- Il arrive éteint. **Revenir en arrière le vide, sans le supprimer** : Cairn ne supprime jamais un serveur. Fais-le sur le panel s'il ne sert plus.
- La facturation n'est pas touchée. Un clone gardé n'est lié à aucun service tant que tu ne le relies pas : Cairn le signale comme serveur sans service, sauf si c'est un [environnement de test](#environnement-de-test).

Il faut une clé Application qui peut **écrire** les serveurs, comme pour suspendre.

## Environnement de test

Coche « C'est un environnement de test » en clonant un serveur, ou dis-le plus tard sur sa fiche (« Ce serveur n'est pas vendu ? »). La même fiche sert pour un serveur interne, comme un serveur de l'équipe.

- Cairn ne le signale plus comme serveur sans service (D03), dans la console, les alertes et la ligne de commande.
- **Gardé jusqu'au** : facultatif. Après cette date, il est signalé de nouveau. Cairn ne l'arrête pas et ne le supprime pas.
- **Recopier depuis l'original** remplit le formulaire de copie habituel, dans ce sens-là. Ce que tu as changé dans l'environnement de test est remplacé, après ta confirmation.
- La liste des serveurs a un filtre « Interne ou de test ».
- Une copie contient les données des clients de l'original : protège-la autant que lui.

## Ce que Cairn ne fait pas

- Copier une base MongoDB. Une base installée dans les fichiers du serveur, comme SQLite, est copiée avec eux.
- Changer les réglages des plugins : le nouveau nom et le nouveau mot de passe d'une base copiée sont à y écrire toi-même.
- Copier une base d'un autre hébergeur qui n'est pas ouverte depuis Internet : elle est listée à la fin ; exporte-la depuis phpMyAdmin ou avec `mysqldump`.
- Copier les ports, la commande de démarrage ou l'image Docker vers un serveur qui existe déjà : c'est le panel qui les lui donne.
- Supprimer l'ancien serveur : c'est à toi.
- Envoyer un fichier qui, compressé, dépasse la limite d'envoi du node (« Upload Size ») : augmente-la.

## Serveurs de plusieurs dizaines de Go

- **Place sur les nodes.** Au départ, celle d'une sauvegarde du serveur. À l'arrivée, celle des fichiers, de la sauvegarde d'avant, puis d'une sauvegarde de contrôle, supprimée à la fin.
- **Place sur la machine de Cairn** : 512 Mo dans son dossier temporaire, quelle que soit la taille du serveur. Un fichier plus gros part seul, et demande au plus sa propre taille.
- **« Upload Size » du node d'arrivée** : elle doit dépasser le plus gros fichier une fois compressé. Vérifie-la avant : ce refus n'arrive qu'au moment du fichier.
- **Pelican et sauvegardes sur un S3 à une adresse privée** : Wings refuse de les restaurer, et le panel répond seulement « 500 ». Le retour en arrière ne marche donc pas tant que l'adresse n'est pas dans `system.backups.restore_host_allowlist` de la configuration de Wings. À régler **avant** la première copie. La sauvegarde, elle, n'est pas perdue.
- **Réseau coupé** : Cairn redemande la sauvegarde et continue où il en était, plusieurs fois si besoin. Un node renvoie tout depuis le début, et Cairn laisse passer ce qu'il a déjà lu ; un stockage S3 repart au bon endroit. Un envoi coupé est renvoyé, par morceaux de 512 Mo au plus. Une source lue par SFTP ou une archive ne reprend pas seule : c'est l'opération qui se reprend.
- **Cairn arrêté en pleine copie** : à la reprise, au-delà de 5 Go, il regarde d'abord ce qui est arrivé et n'envoie que le reste. En dessous, il renvoie tout.
- Une étape a 24 heures au plus.

## Changer les domaines

Une fois la copie gardée, « Voir et changer les domaines » montre les enregistrements DNS qui mènent à l'ancien serveur, avec les adresses du nouveau. Il faut les droits d'agir sur l'infrastructure et sur le réseau.

- **A et AAAA** : seulement si le nom est relié à ce serveur ou à son service (page **Domaines**). Une adresse seule peut être celle de plusieurs serveurs. Le nom d'une machine n'est jamais proposé.
- **SRV** (`_minecraft._tcp…`) : quand l'adresse et le port sont ceux de l'ancien serveur. Priorité et poids sont gardés. Si son nom ne mène pas à la nouvelle machine, Cairn prend le nom de celle-ci.
- La nouvelle adresse n'est choisie d'avance que si elle est sûre. Rien n'est écrit avant ta confirmation, et Cairn relit l'enregistrement juste avant : s'il a changé, il n'y touche pas.
- « Remettre les domaines » les ramène à l'ancien serveur.
- Les domaines gérés chez **Cloudflare**, chez **OVHcloud** et sur un serveur **PowerDNS** peuvent changer. La clé doit pouvoir écrire ; avec une clé en lecture, Cairn montre les domaines mais n'y touche pas.
  - Cloudflare : droit `DNS Edit` sur ces zones.
  - OVHcloud : `PUT` sur `/domain/zone/*/record/*` et `POST` sur `/domain/zone/*/refresh`, en plus de la lecture. Si l'enregistrement est écrit mais que la zone n'a pas pu être publiée, recommence : Cairn finit sans rien écrire deux fois.
  - PowerDNS : la clé de l'API peut tout. Sur une zone copiée d'un autre serveur (« Slave »), Cairn refuse : branche le serveur principal.

Pas pris en charge : CNAME, tunnels, les autres DNS, serveur importé d'un autre hébergeur (Cairn ne connaît pas son ancienne adresse).

## Importer depuis un autre hébergeur

**Serveurs des clients › Transferts › Importer un serveur.** Le serveur de destination se prépare de la même façon ; la suite (copie, comparaison, garder ou revenir en arrière) est identique.

- **Son panel est Pterodactyl ou Pelican** : l'adresse de la page du serveur (`https://panel…/server/1a2b3c4d`) et une clé API créée dans le compte du client. Une sauvegarde est créée là-bas, puis supprimée à la fin : il faut qu'il en reste une de libre.
- **Un autre panel** : un lien `https` direct vers une archive `.zip` ou `.tar.gz`. Le site doit permettre la lecture par morceaux pour un `.zip` (la plupart le font). Si les fichiers sont rangés dans un dossier de l'archive, indique-le : son contenu arrive à la racine du serveur.
- **Seulement un accès SFTP** : `sftp://compte@serveur:port`, son mot de passe ou sa clé SSH privée, et le dossier à prendre (vide : celui où le compte arrive).
  - La première fois, Cairn montre l'empreinte du serveur sans rien envoyer de secret. Compare-la avec celle que donne l'autre hébergeur, puis relance. Si elle change ensuite, la copie s'arrête.
  - Arrête d'abord le serveur là-bas : sans panel, Cairn ne peut ni l'arrêter ni en faire une sauvegarde. Un fichier qui change pendant la lecture arrête la copie, ou fait échouer la comparaison.
  - Chaque fichier est relu une deuxième fois pour la comparaison : compte deux lectures complètes.
  - La clé SSH se colle en entier, au format OpenSSH ou PEM. Si elle a une phrase secrète, écris-la à la place du mot de passe. Une clé PuTTY (`.ppk`) s'exporte d'abord au format OpenSSH, avec PuTTYgen.

**Ses bases MySQL et MariaDB** suivent aussi, chacune dans une nouvelle base du serveur de destination, relue et comparée ligne par ligne :

- Celles que donne son panel Pterodactyl ou Pelican, si la case est cochée. La clé doit pouvoir lire les bases et leur mot de passe.
- Trois autres au plus, décrites par toi ou par le client : `mysql://compte@serveur:3306/base` et le mot de passe. Cairn essaie d'y entrer avant de commencer.
- Chacune doit être joignable depuis Internet. Beaucoup d'hébergeurs ne l'ouvrent pas : demande-leur un accès distant pour l'adresse de Cairn. Une adresse privée est toujours refusée.
- La connexion est chiffrée si ce serveur le propose, sans vérifier son certificat. Change le mot de passe de l'ancienne base ensuite, ou supprime son compte.
- La nouvelle base accepte les connexions de partout (`%`) : l'ancienne règle désigne souvent une machine de l'autre hébergeur. Resserre-la sur le panel si besoin.

La clé et l'adresse sont chiffrées avec `cairn.key`, jamais réaffichées, et effacées quand le transfert est gardé ou annulé. Supprime ensuite la clé chez l'autre hébergeur.
Cairn ne joint que des adresses publiques, sans passer par un proxy. Un ancien serveur dans ton propre réseau s'ajoute comme une source, puis se copie normalement.
Pas de FTP : ni le mot de passe ni les fichiers n'y sont chiffrés. Fais une archive.

## Exporter un serveur

**Serveurs des clients › Transferts › Exporter un serveur**, ou « Exporter ses fichiers » sur la fiche d'un serveur : une archive `.tar.gz` de tous ses fichiers, pour un client qui part ou pour toi.

1. Le panel fait l'archive et la garde. Il faut une sauvegarde de libre ; `.pteroignore` et `.pelicanignore` ne sont pas appliqués.
2. Cairn la relit en entier pour savoir qu'elle est bonne, et compte ses fichiers.
3. Tu la télécharges autant de fois qu'il faut. Cairn n'en garde pas de copie.
4. Tu la supprimes, ou Cairn le fait à la date choisie au départ : 1, 7 ou 30 jours après qu'elle est prête. Sans date, **elle ne se supprime pas toute seule** et occupe la place d'une sauvegarde. La suppression prévue se voit dans **Opérations**, où tu peux l'arrêter.

- L'archive n'est pas chiffrée et peut contenir des mots de passe. Il faut le droit d'agir sur l'infrastructure, et chaque téléchargement est dans l'historique.
- **Bases de données MySQL et MariaDB** : coche « Ajouter les bases de données ». Cairn les écrit en SQL dans un dossier `cairn-bases-…` du serveur, fait l'archive, puis retire ce dossier. C'est le seul moment où un export écrit sur le serveur, et rien d'autre n'y change.
  - Cairn doit pouvoir joindre leur serveur, [comme pour une copie](#bases-de-données-mysql-et-mariadb). Une base qu'il ne peut pas lire est listée avec la raison, sans arrêter l'export.
  - Le disque du serveur doit avoir la place de les recevoir, compressées.
  - `LISEZMOI.txt`, dans ce dossier, donne la commande pour les remettre : `gunzip -c NOM/*.sql.gz | mysql …`.
  - Un export arrêté en route laisse le dossier : la page le dit, et reprendre l'opération ou supprimer l'archive le retire.
- Le démarrage, les ports et les tâches du panel n'y sont pas.
- Un téléchargement a douze heures. Coupé, il reprend où il s'était arrêté : Cairn relit alors le début de l'archive chez le panel sans te le renvoyer. La page donne la somme SHA-256 du fichier, pour vérifier ce que tu as reçu. Une archive faite avant cette version se recommence du début. Un proxy devant Cairn peut avoir une limite plus courte.
- Une archive à la fois par serveur.

### Par le client lui-même

Coche « Laisser les titulaires exporter tout leur serveur » dans **Réglages > Espace client** (décoché au départ ; il faut aussi les laisser télécharger leurs sauvegardes).
Le titulaire trouve alors « Exporter tout le serveur » dans « Mes sauvegardes » : fichiers et bases de données dans une seule archive, sans passer par l'équipe.

- L'export est le même que le tien, et apparaît dans **Transferts** au nom de `client:…`. Il est supprimé après sept jours, ce que la page annonce au client.
- Le lien de téléchargement vient du panel et marche quatre minutes ; le client en redemande un autant de fois qu'il veut. L'archive rejoint aussi la liste de ses sauvegardes : un collaborateur qui peut les télécharger peut la prendre.
- Le client lit s'il manque des bases. Si l'export échoue, Cairn retire ce qu'il a écrit, et l'équipe reçoit l'alerte habituelle.

## Quand un client le demande

Coche « Laisser les clients demander l'import d'un serveur » dans **Réglages > Espace client** (décoché au départ). Le titulaire d'un compte trouve alors
« Mes demandes » dans son espace : l'adresse de son ancien serveur, sa clé, et lequel de ses services doit le recevoir. Un accès SFTP convient aussi, avec un mot de passe ou une clé SSH.

- La demande arrive en haut de **Transferts** et sur le tableau de bord. Rien ne démarre tout seul : tu choisis la destination et tu confirmes, ou tu refuses avec une réponse.
- Pour un accès SFTP, le client peut donner l'empreinte du serveur : si celle que voit Cairn est différente, la copie ne démarre pas. S'il ne l'a pas donnée, Cairn te la montre et tu la compares avant de relancer.
- Le client voit où en est sa demande : en attente, en cours, terminée, annulée ou refusée.
- L'adresse et la clé sont chiffrées avec `portal.key`, jamais affichées à l'équipe, et effacées dès que la demande est traitée. Sans réponse, au bout de 14 jours.
- Trois demandes en attente par client, dix par jour.

L'équipe est prévenue sur ses canaux d'alerte dans la minute (événement `request`, voir [ALERTES.md](ALERTES.md)). Le client lit la réponse dans « Mes notifications », et par e-mail ou sur son téléphone s'il l'a choisi ([PORTAL.md](PORTAL.md)). Changer le titulaire d'un service se fait toujours dans la facturation.

## Essayé

Avec Pterodactyl 1.15.3 et Wings 1.13.6, deux nodes, 409 fichiers et 189 Mo : copie, retour en arrière, Cairn tué en pleine copie puis reprise,
deuxième copie qui n'envoie que ce qui a changé.
Avec le même panel, un node, 206 fichiers et 251 Mo : variables et tâches reprises, puis remises comme avant, puis gardées et activées ; service relié, et le client voit le nouveau serveur.
Le même jour, 207 fichiers et 269 Mo : départ une minute plus tard, vitesse limitée à 4 puis à 40 Mo/s, temps restant, dossiers laissés de côté, bilan.
Domaines : dans la console, avec un faux Cloudflare ; pas avec un vrai compte. PowerDNS : lecture, changement et retour en arrière sur un vrai serveur 4.9. OVHcloud : tests automatiques seulement, écrits d'après la documentation de son API ; pas avec un vrai compte.
Seulement avec des tests automatiques : l'alerte, les réglages lus chez un autre hébergeur.
Pterodactyl 2.0.0-beta.4, le 2 janvier 2027 (Wings 1.13.6, deux nodes, très petits serveurs) : inventaire, mesures, redémarrage, cause d'un arrêt, suspension, sauvegardes, clone puis retour en arrière ; variables, tâches planifiées et bases créées puis retirées. Cette version n'est pas encore stable : à refaire avec la 2.0.0.
Pelican, le 31 décembre 2026 (panel 1.0.1, Wings 1.0.0, un node, petits serveurs) : copie gardée puis annulée, variables, tâches planifiées, base MariaDB, clone et export. Pelican ajoute à ses sauvegardes un fichier `.pelicanconfig` qui décrit le serveur (nom, ports, variables) : Cairn ne le copie pas. Deux copies en même temps (1 506 et 1 505 fichiers, environ 60 Mo chacune) : 12 s, tous les fichiers identiques.

Import : le même serveur lu avec la seule clé client, et des archives `.zip` et `.tar.gz` publiques. Export : 209 fichiers et 274 Mo, téléchargement coupé puis repris, même somme, suppression à la date (avancée pour l'essai). SFTP : 209 fichiers et 274 Mo lus par le vrai SFTP de Wings, identiques à l'arrivée ; empreinte et mauvais mot de passe compris. Clé SSH et demande faite par un client dans son espace : 1 509 fichiers identiques sur Pelican, puis retour en arrière. Pour ces essais, le refus des adresses privées était levé. Pas encore essayé : le panel ou le SFTP d'un vrai autre hébergeur. Pelican lu avec la seule clé client : 1 505 fichiers et 58 Mo, puis retour en arrière. Sauvegardes de Pelican gardées sur S3 (Garage) : même essai, copie et retour en arrière. Pas encore essayé : la reprise d'une lecture sur un vrai S3.
Gros serveur, avec Pterodactyl et Wings 1.13.6, un node, tout sur la même machine : 40 025 fichiers et 21 Go, dont un de 900 Mo et quatre de 3 Go qui se compressent bien. Copie en 1 min 30, contrôle en 1 min, tous les fichiers identiques, retour en arrière en 10 s ; 42 Mo de mémoire pour Cairn. Le même, Wings tué net en pleine copie puis relancé : la copie finit seule, tous les fichiers identiques. Pas encore essayé entre deux machines reliées par Internet, où c'est le réseau qui décide du temps.
Anciens fichiers retirés, sur le même panel : 707 fichiers, dont quatre morceaux d'un ancien monde et des noms avec accents et espaces, supprimés deux fois de suite, puis tous remis par le retour en arrière.
Avec de faux nodes sur la même machine : 200 480 fichiers et 120 Go que rien ne compresse, lecture coupée deux fois et envoi coupé une fois. Copie en 11 min, tous les fichiers identiques, 240 Mo de mémoire au plus, faux nodes compris.

## Ajouter un autre système

Une extension peut aussi donner et recevoir ses serveurs : voir [EXTENSION-SDK.md](EXTENSION-SDK.md#copier-un-serveur-apporté).
Un adaptateur qui remplit `core.Mover` et `core.Place` (`internal/core/place.go`) sait donner et recevoir un serveur : une sauvegarde lue en `tar.gz`,
un `tar.gz` à dépaqueter. Pour lire seulement, `core.Source` suffit. `core.Tuned` et `core.Tuner` (`internal/core/setup.go`) ajoutent les variables et les tâches. Le reste (`internal/transfer`, pages, reprise) ne change pas. Pour essayer sur un panel jetable, voir `internal/transfer/live_test.go`.
