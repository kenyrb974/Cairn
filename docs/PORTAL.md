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
   read -rsp 'Nouveau mot de passe de cairn_portal : ' CAIRN_PORTAL_MONGO_PASSWORD; export CAIRN_PORTAL_MONGO_PASSWORD
   mongosh "mongodb://root@localhost:27017/admin" deploy/mongo-portal.js
   unset CAIRN_PORTAL_MONGO_PASSWORD
   ```

3. Lance l'espace client avec ce compte. Il lit seulement la section `store` de `cairn.json` :

   ```sh
   export CAIRN_PORTAL_MONGO_URI='mongodb://cairn_portal:...@127.0.0.1:27017/cairn?authSource=cairn'
   cairn portal -listen 127.0.0.1:8081 -tls-proxy
   ```

   Sans fichier `cairn.json`, cette adresse suffit (base `cairn`).
   Pour un essai sur ta machine, sans `-tls-proxy`, il accepte aussi le compte de la console et dit ce qu'il faudra corriger.
4. Mets un reverse proxy avec TLS devant lui, comme pour la console ([INSTALL.md](INSTALL.md#reverse-proxy-et-tls)), avec un autre nom,
   par exemple `clients.example.com` vers `127.0.0.1:8081`. Il doit transmettre `Host` et `X-Forwarded-For`.
   Pour tout garder sous un seul nom, avec la console sur `/admin` : [INSTALL.md](INSTALL.md#une-seule-adresse--espace-client-à-la-racine-console-sur-admin).
5. Dans la console, ouvre **Réglages > Espace client** : remplis l'adresse publique, puis coche « Ouvrir l'espace client ».
6. Sur la fiche d'un client, clique sur « Créer un accès ». Cairn lui envoie le lien si tu as réglé les [e-mails](#e-mails), sinon envoie-le
   toi-même.

Avec systemd : `deploy/systemd/cairn-portal.service`. Avec Docker Compose : remplis `CAIRN_PORTAL_MONGO_PASSWORD` dans `deploy/.env`, puis

```sh
docker compose -f deploy/compose.yaml up -d
docker compose -f deploy/compose.yaml cp deploy/mongo-portal.js mongo:/tmp/mongo-portal.js
docker compose -f deploy/compose.yaml exec mongo sh -c 'mongosh "mongodb://root:$MONGO_INITDB_ROOT_PASSWORD@localhost/admin" /tmp/mongo-portal.js'
docker compose -f deploy/compose.yaml --profile portal up -d
```

Pour relancer le script après une mise à jour, garde la ligne `cp` : un conteneur MongoDB déjà lancé garde l'ancien script quand le fichier est remplacé.

### Ce que Cairn refuse en production

Avec `-tls-proxy`, un certificat ou une adresse du réseau, l'espace client **ne démarre pas** si une faille chez lui ouvrirait la console :

- son compte MongoDB peut faire plus que celui de `deploy/mongo-portal.js` ;
- MongoDB ne contrôle pas les mots de passe (`authorization` désactivé) ;
- `CAIRN_SECRET_KEY` ou `CAIRN_MONGO_URI`, qui sont à la console, est dans son environnement ;
- il peut lire `cairn.key` : donne-lui son propre compte système et son propre dossier.

Le message dit quoi corriger. L'unité systemd et le fichier Compose fournis respectent ces règles. Le temps d'une réparation,
`-allow-unsafe` le laisse démarrer et garde les avertissements dans son journal.

## Ce que voit un client

| Page | Contenu | Ce qui n'y est pas |
| --- | --- | --- |
| Accueil | Services actifs, prochaine échéance, dernière sauvegarde, ce qui est à regarder, puis six services au plus | Rien de plus que les autres pages que cet accès ouvre |
| Mes services | État, échéance, formule, adresse : le nom de domaine du client puis l'adresse IP principale, avec son port sauf 25565. Les autres sont sur la page du service | Machines, identifiants internes, adresses privées |
| Redémarrer un serveur | Sur la page du service, avec le résultat ([plus bas](#redémarrer-un-serveur)) | Titulaire, et collaborateurs à qui il en donne le droit ; seulement si tu l'as permis |
| Mes statistiques | Services actifs, échéances, sauvegardes ; processeur, mémoire, disque et réseau de ses serveurs, sur 24 heures, 7 jours, 30 jours ou un an ([plus bas](#mesures-des-serveurs)) | Joueurs : seulement si l'hébergeur les compte et les montre, sinon la page le dit |
| Mes sauvegardes | Liste, résultat, retard ; créer, télécharger et restaurer si tu l'as permis ([plus bas](#sauvegardes-en-libre-service)) | Lieu de stockage |
| Mes protections | Nom masqué derrière Cloudflare ou adresse visible, sauvegardes à jour | Attaques : Cairn ne les mesure pas, la page le dit |
| Incidents | Incidents et maintenances publics qui touchent ses services, avec leur suivi ([plus bas](#incidents-qui-touchent-un-service)) | Le nom des machines ; seulement si tu l'as permis |
| Mes tickets | Titre, état et date de ses tickets, avec un lien pour répondre ([TICKETS.md](TICKETS.md#montrer-ses-tickets-à-un-client)) | Les messages. Réservée au titulaire, et seulement si tu l'as permis |
| Mes collaborateurs | Inviter, limiter à des pages, des services ou une durée, changer ces droits, retirer | Réservée au titulaire. Décoche « Laisser les clients inviter des collaborateurs » pour fermer les invitations et les changements : ceux déjà invités restent |
| Pages d'extensions | Ce qu'une extension approuvée prépare pour ce client | Titulaire, et collaborateurs à qui il en donne le droit si l'extension le permet ; rien si aucune extension n'en propose |
| Mes demandes | Demander la copie d'un serveur qu'il a ailleurs ([TRANSFERTS.md](TRANSFERTS.md#quand-un-client-le-demande)) | Réservée au titulaire, et seulement si tu l'as permis |
| Céder un service | Donner un de ses services à un autre client ([plus bas](#céder-un-service)) | Réservée au titulaire, et seulement si tu l'as permis |
| Mes notifications | Suspension, échéance, sauvegarde en échec ou en retard, annonces publiques, réponse à une demande ou à une cession | Par e-mail ou sur son téléphone seulement si le client le demande |
| Application mobile | Installer cet espace sur un téléphone, y activer les notifications ([plus bas](#application-mobile-et-notifications)) | Seulement si tu l'as permis |

## Mesures des serveurs

Rien à régler : si la console mesure un serveur de panel ([PERFORMANCES.md](PERFORMANCES.md)), son client voit ces mesures. Sans clé client
sur le panel, la page dit que rien n'est mesuré.

- Après chaque passage, toutes les 5 minutes, la console enregistre à part (`portal_usage`) les courbes de chaque service d'un client qui a un
  accès. L'espace client ne lit pas les mesures elles-mêmes, qui citent toutes les machines.
- Les joueurs connectés s'ajoutent si les deux cases de la page Performances sont cochées ([PERFORMANCES.md](PERFORMANCES.md#joueurs-connectés)).
- Un serveur partagé avec un autre client, ou relié sans certitude, n'est pas montré.
- Un collaborateur a besoin du droit « Statistiques » et ne voit que ses services. Sans mesure depuis 24 heures, la courbe disparaît.
- Les courbes sur 30 jours (un point par demi-journée) et un an (un point par semaine) sont refaites une fois par heure. Elles ne remontent
  jamais avant la création du service, quand la facturation donne cette date : le serveur a pu être celui d'un autre client.

### Alertes choisies par le client

Désactivées au départ : coche « Laisser les clients choisir des alertes de consommation » dans **Réglages > Espace client**. Sur la page
d'un serveur mesuré, chaque personne choisit alors un pourcentage de processeur, de mémoire ou de disque.

- Vérifié par `cairn portal` toutes les 5 minutes. Le processeur et la mémoire doivent rester au-dessus pendant deux tranches d'une
  demi-heure de suite ; le disque est comparé à la dernière mesure. L'alerte finit cinq points sous le seuil.
- Elle s'affiche dans « Mes notifications », et part par e-mail si la personne a coché « Consommation au-dessus de mes seuils » dans
  « Mon compte ». Un seul message par dépassement.
- Sans mesure récente, rien ne change : Cairn n'annonce ni dépassement ni retour au calme.
- L'équipe ne reçoit pas ces alertes, elle a les siennes ([PERFORMANCES.md](PERFORMANCES.md)).

## Incidents qui touchent un service

Désactivé au départ : coche « Dire aux clients quels services un incident touche » dans **Réglages > Espace client**. Il faut que la page de
statut et l'incident soient publics ([STATUS.md](STATUS.md)).

- Cairn part des machines de l'incident : celles choisies depuis leur page ou dans le centre d'incidents, et celles que mesurent les composants cochés. Un incident sans
  machine reste une annonce pour tout le monde.
- Un service est touché quand son serveur, le node, la machine virtuelle qui porte ce node ou son hôte est concerné. Un lien incertain
  entre un service et un serveur ne compte pas.
- Le client voit la page « Incidents », un bandeau sur la page du service et ses services dans la notification. Il peut demander un e-mail
  pour ces incidents seulement, sans les autres annonces.
- L'espace client ne lit que des empreintes des machines, jamais leur nom. Relis tout de même ton texte : il est montré tel quel.
- Le calcul suit l'emplacement actuel : un serveur déplacé depuis suit les incidents de sa nouvelle machine.

## Redémarrer un serveur

Désactivé au départ : coche « Laisser les clients redémarrer leurs serveurs » dans Clients › Espace client. Il faut la clé qui permet déjà
à la console de redémarrer un serveur.

- L'espace client n'agit pas : il dépose la demande dans la base (`portal_entries`). La console relit le réglage, l'accès, le service et son
  serveur, puis redémarre et vérifie. La demande apparaît dans Opérations et dans le journal d'audit, au nom de `client:…`.
- Refusé : service qui n'est pas actif, serveur suspendu, lien non certain, ou serveur partagé avec un autre client.
- Une fois toutes les cinq minutes par service, dix fois par heure par client.
- Un collaborateur déjà invité ne reçoit pas ce droit : le titulaire le lui donne avec « Modifier », dans « Mes collaborateurs ».
- Une demande que la console n'a pas prise en dix minutes est abandonnée. Interrompue en route, elle n'est jamais refaite toute seule.

## VPS Proxmox

Un service peut être relié à une VM ou à un conteneur Proxmox. Un administrateur le choisit dans la fiche du service, **Choisir le serveur ou
le VPS à la main** (ou dans `mapping.json`) : Cairn ne devine jamais ce lien, car une erreur montrerait la machine d'un autre. Les modèles et
les VM qui portent un node de panel ne sont pas proposés, et une machine ne sert qu'un service. Attention : la liste contient aussi tes autres VM internes.

Le client voit alors :

- si son VPS est en marche ou arrêté, et les adresses publiques données par la facturation ;
- son processeur, sa mémoire et son réseau, et le disque d'un conteneur (Proxmox ne connaît pas le disque utilisé d'une VM) ;
- la date, la taille et l'état de ses sauvegardes Proxmox ou PBS, sans leur nom ;
- le bouton de redémarrage, si tu l'as permis plus haut et si le jeton de Cairn en a le droit.

Le nom de la machine, son numéro et son hôte ne lui sont jamais montrés. Le redémarrage demande au système du VPS de s'arrêter, puis le relance ;
un VPS arrêté est démarré. Cairn ne coupe jamais le courant d'un VPS qui n'obéit pas.

Le rôle `PVEAuditor` ne permet pas de redémarrer. Donne ce droit au jeton de Cairn, machine par machine :

```sh
pveum role add CairnRedemarrage -privs VM.PowerMgmt
pveum acl modify /vms/310 -token 'cairn@pve!cairn' -role CairnRedemarrage
pveum acl modify /vms/310 -token 'cairn@pve!cairn' -role PVEAuditor
```

Un droit posé sur `/vms/310` remplace celui hérité de `/` : c'est pourquoi `PVEAuditor` est redonné. Avec la séparation des privilèges, le compte
`cairn@pve` doit avoir les mêmes droits que son jeton. Sans `VM.PowerMgmt`, le bouton n'apparaît pas.

Essayé avec un faux Proxmox seulement.

## Sauvegardes en libre-service

Trois cases dans Clients › Espace client, décochées au départ : laisser les clients **sauvegarder** leurs serveurs, **télécharger** leurs
sauvegardes, les **restaurer**. Il faut la clé client du panel, comme pour un redémarrage, et une source `pterodactyl-backups` ou
`pelican-backups` ([BACKUPS.md](BACKUPS.md)) pour que la liste soit remplie. Les mêmes contrôles s'appliquent : la console relit tout avant d'agir.

- **Créer** : le panel garde la sauvegarde, et sa limite par serveur s'applique. Une toutes les dix minutes par service, cinq par heure par
  client. Elle rejoint la liste au prochain inventaire.
- **Télécharger** : le panel donne un lien signé, pour ce fichier seulement. L'espace client ne le montre qu'à la personne qui l'a demandé,
  pendant quatre minutes. Il mène à la machine du serveur ou au stockage S3 : le client doit pouvoir les joindre, et il en voit le nom.
- **Protéger** : avec la première case, celui qui peut créer une sauvegarde peut aussi la verrouiller dans le panel, ou retirer ce verrou. Le panel refuse alors
  de la supprimer. Elle compte toujours dans la limite du serveur. Pas pour un serveur apporté par une extension.
- **Restaurer** : après une case à cocher. Tous les fichiers sont remplacés, le serveur s'arrête, puis Cairn le redémarre s'il tournait.
  Une sauvegarde demandée ici contient tous les fichiers. Une autre, faite dans le panel, n'a pas ceux que `.pteroignore` ou `.pelicanignore` exclut, et la restauration les
  efface : la page le dit avant la case.
  Cairn lit dans l'activité du panel si la restauration a réussi ; quand il ne peut pas le savoir, il le dit.
- Seules les sauvegardes du panel, réussies, peuvent être téléchargées ou restaurées. Celles d'un stockage à part restent en lecture.
- **Demander la restauration d'une sauvegarde gardée ailleurs**, avec une quatrième case, décochée au départ. Le titulaire ouvre la sauvegarde et
  envoie sa demande. Elle arrive dans **Transferts** comme une demande d'import : quelqu'un de l'équipe la lance ou la refuse, et le client voit
  la réponse dans « Mes demandes ». Seulement pour un stockage S3 ou un dossier ([BACKUPS.md](BACKUPS.md#remettre-une-sauvegarde-gardée-ailleurs)).
- Trois droits séparés pour un collaborateur ou un jeton : créer et protéger, restaurer, télécharger. Télécharger donne tous les fichiers du serveur,
  mots de passe compris.

## Exporter tout un serveur

Une case à part, décochée au départ, pour le titulaire seulement : voir [TRANSFERTS.md](TRANSFERTS.md#par-le-client-lui-même). Il n'y a pas de route d'API pour le lancer ; les téléchargements suivent les règles des sauvegardes.

## Céder un service

Coche « Laisser les clients céder un service à un autre client » dans **Réglages > Espace client** (décoché au départ).

1. Le titulaire choisit un service et reçoit un lien, affiché une seule fois. Il l'envoie lui-même.
2. L'autre client ouvre le lien avec son propre compte et accepte. Il ne voit que le nom du service et celui de la personne qui cède.
3. Le premier voit le nom et l'adresse e-mail de cette personne, et confirme : un lien peut tomber entre de mauvaises mains.
4. La cession arrive dans **Clients > Cessions de services** et sur l'accueil (permission `customers`). Cairn y dit ce qu'il a vérifié (plus bas). Tu changes le titulaire dans la facturation
   et le propriétaire dans le panel, puis tu la marques comme faite, ou tu la refuses avec une réponse que les deux lisent.

- **Cairn ne change ni la facturation, ni le panel.** Le service reste au premier client tant que la facturation le dit. La page de l'équipe signale
  si la dernière lecture le donne au nouveau.
- Deux conditions facultatives, sous la case : un service actif dont l'échéance n'est pas passée, et un âge minimum. Elles sont vérifiées à la
  création du lien, à l'acceptation et à la confirmation. Un service dont la facturation ne donne pas la date de création n'est pas refusé pour son âge.
- Pour l'équipe, Cairn vérifie : facture impayée sur ce service, service actif et à jour, client qui reçoit dans la même facturation, serveur
  partagé avec un autre service. Il ne bloque rien ici, et dit quand il ne sait pas.
- Pense aux collaborateurs et aux utilisateurs invités dans le panel : Cairn ne les vérifie pas.
- Les deux clients doivent déjà exister dans la facturation et avoir un accès à l'espace client.
- Chacun peut annuler jusqu'à ce que l'équipe termine. Les clients ont 14 jours pour se mettre d'accord ; l'équipe n'a pas de limite.
- Cinq cessions en cours par client, une par service, dix par jour.
- Il n'y a pas de route d'API pour cela.

## Lien vers le panel

Dans **Réglages > Espace client**, donne l'adresse à laquelle tes clients ouvrent chaque panel Pterodactyl ou Pelican, par exemple
`https://panel.example.com`. La page d'un service montre alors un bouton vers son serveur dans ce panel.

- Cairn ne reprend pas l'adresse de `cairn.json` : elle peut être interne. Sans adresse remplie, il n'y a pas de bouton.
- Le bouton n'apparaît que si le lien entre le service et le serveur est sûr. Il ne connecte pas le client : le panel lui demande son compte.
- L'adresse contient le début de l'identifiant du serveur, que le client voit déjà dans son panel. Elle n'ouvre rien à elle seule.

## Liens utiles

Dans **Réglages > Espace client**, ajoute jusqu'à dix liens vers tes autres sites : ta boutique, les factures, ton support. Ils sont en bas du menu,
pour tous les clients et leurs collaborateurs. Une adresse commence par `https://`. Un lien ne connecte pas le client : l'autre site lui demande son compte.

## Sessions

Un client reste connecté quand `cairn portal` redémarre : 12 heures au plus, 2 heures sans visite. MongoDB garde l'empreinte du cookie,
jamais le cookie, et efface les sessions finies. Elles ne sont pas dans les sauvegardes de Cairn : une restauration ne reconnecte personne.

## Page Sécurité

Coche « Montrer aux clients leurs connexions » dans **Réglages > Espace client**. Chaque personne, collaborateurs compris, voit alors pour son compte :

- ses sessions ouvertes, avec l'appareil et l'adresse IP. Elle peut en fermer une, ou toutes les autres ;
- ses vingt dernières connexions, et à part les dix dernières tentatives refusées : quelqu'un qui essaie des mots de passe n'efface pas les vraies connexions de la liste ;
- si tu as réglé les [e-mails](#e-mails), le choix « Connexion depuis un nouvel appareil » dans « Mon compte », décoché au départ.

Cairn garde l'adresse IP et le nom de l'appareil 90 jours au plus, dans le compte du client. Sans cette case, il ne les écrit pas ; la décocher efface l'historique tout de suite, et les
sessions déjà ouvertes gardent les leurs jusqu'à leur fin. Le journal d'audit de l'équipe, lui, reçoit l'adresse IP des connexions dans les deux cas. Le nom de l'appareil vient du navigateur, qui peut mentir.

## Historique

Coche « Montrer aux clients l'historique de leurs opérations » dans **Réglages > Espace client**. La page « Historique » dit alors qui a fait
quoi, quand, et avec quel résultat : redémarrages, sauvegardes demandées, restaurées ou téléchargées, collaborateurs, jetons d'API, demandes
d'import, cessions et formulaires d'extensions.

- Un titulaire voit tout. Un collaborateur a besoin du droit « Historique », et ne voit que ce qui touche ses services.
- Ce que ton équipe fait depuis la console n'y est pas : c'est dans le journal d'audit, que les clients ne voient pas.
- Gardé un an, 500 lignes affichées au plus. Décocher la case efface tout l'historique ; le journal d'audit, lui, ne change pas.
- Relance `deploy/mongo-portal.js` avant de cocher : le compte de l'espace client reçoit la lecture et l'ajout dans `portal_events`. Sans ce
  droit, les opérations marchent quand même, mais ne sont pas notées et la page ne s'ouvre pas.

## E-mails

Facultatifs. Dans **Réglages > Espace client > E-mails aux clients**, donne ton serveur d'envoi. Cairn n'enregistre rien tant qu'un message
d'essai n'est pas parti. L'espace client écrit alors dans trois cas :

| Message | Quand |
| --- | --- |
| Invitation | Créée par l'équipe ou par un titulaire. Le lien reste affiché, au cas où le message n'arrive pas |
| Mot de passe oublié | Demandé depuis la page de connexion. Le lien sert une fois, dans l'heure. La double authentification reste demandée |
| Du nouveau | Seulement ce que le client a coché dans « Mon compte » : services, sauvegardes, annonces, réponses à ses demandes, incidents qui touchent ses services et alertes de consommation si tu les permets, messages des extensions s'il en a. Vérifié toutes les 5 minutes |

- Rien n'est coché au départ : ta facturation écrit souvent déjà aux clients pour leurs échéances.
- Le serveur doit accepter TLS (port 465, ou STARTTLS), sauf s'il est sur la même machine.
- Son mot de passe est chiffré avec la clé partagée par la console et l'espace client. Sans cette clé, l'espace client n'envoie rien.
- « Mot de passe oublié » répond la même chose, que l'adresse ait un compte ou non. Trois messages au plus d'affilée vers une même adresse, puis un
  toutes les 10 minutes.
- C'est `cairn portal` qui envoie les notifications : elles attendent s'il est arrêté.

**Changer les textes** : lien « Changer les textes » de la même carte, un texte par e-mail et par langue, avec un aperçu. Des mots entre
accolades sont remplacés à l'envoi, comme `{nom}` ou `{lien}` ; la page en donne la liste. Cairn refuse un mot inconnu, et un texte où il manque
un mot obligatoire : un message « mot de passe oublié » sans son lien ne servirait à rien. Texte simple seulement, sans HTML ni image.
Une [distribution](DISTRIBUTION.md#lespace-client) peut donner ses propres textes de départ.

## Application mobile et notifications

Coche « Proposer une application mobile avec notifications » dans **Réglages > Espace client**. Tes clients installent alors l'espace client sur
leur téléphone depuis la page « Application mobile », avec ton nom, ton icône et ton thème. Il n'y a rien à publier sur l'App Store ou Google Play.

| | Installer | Notifications |
| --- | --- | --- |
| iPhone, iPad | Safari, Partager, « Sur l'écran d'accueil » | iOS 16.4 ou plus récent, et seulement dans l'application installée |
| Android | Chrome, « Installer » | Dans l'application ou dans le navigateur |
| Ordinateur | Chrome ou Edge | Chrome, Edge, Firefox, Safari |

- **Ce qui prévient** : services, sauvegardes, annonces et incidents, réponses aux tickets, consommation et connexion depuis un nouvel appareil, selon ce que
  tu permets. Tout est coché au départ, puisque le client vient de demander des notifications ; il décoche ce qu'il ne veut pas.
- **Quand** : `cairn portal` vérifie toutes les 5 minutes, comme pour les e-mails. Au-delà de trois nouveautés d'un coup, une seule notification les résume.
- **Où** : dix appareils par compte, que le client voit et retire. Se déconnecter arrête les notifications sur cet appareil ; une session qui finit toute
  seule, non. Quand le client change son mot de passe, ses autres appareils sont retirés. Quand c'est toi qui le changes, tous se taisent jusqu'à ce
  qu'il se reconnecte dessus.
- **Ouvrir avec Face ID ou l'empreinte** : voir plus bas.
- **Vie privée** : le message passe par le service d'Apple, de Google, de Mozilla ou de Microsoft, chiffré pour l'appareil : ce service ne peut pas le lire. Il
  s'affiche en revanche sur l'écran verrouillé, avec le nom du service concerné. Cairn garde le nom de l'appareil et l'adresse que son navigateur a donnée.
- **Réseau** : `cairn portal` doit pouvoir joindre en HTTPS `fcm.googleapis.com`, `*.push.apple.com`, `updates.push.services.mozilla.com` et
  `*.notify.windows.com`. Il n'écrit à aucune autre adresse. L'espace client doit être en HTTPS, avec un certificat que les téléphones reconnaissent.
- **Clé** : la console en crée une quand tu coches la case, chiffrée avec la clé partagée par la console et l'espace client. Si cette clé partagée est perdue,
  enregistre de nouveau ces réglages : chaque client devra réactiver ses notifications.
- **Icône** : tirée de ton icône ou de ton logo en PNG, 512 pixels de côté si possible, posé sur le fond du thème. Un SVG ne suffit pas : sans PNG, c'est
  l'icône de Cairn.
- Un fournisseur de connexion à redemander toutes les quelques heures ne l'est pas pour les notifications. Pour couper quelqu'un tout de suite, retire son accès.
- Rien ne marche hors connexion : l'application montre toujours les données du moment, et n'en garde aucune sur le téléphone.

### Ouvrir l'application avec Face ID ou l'empreinte

Une session dure 2 heures sans visite, 12 au plus, sur un téléphone comme ailleurs. Dans l'application installée, le client peut activer « Ouvrir sans mot de
passe » (page « Application mobile ») : le téléphone le reconnaît, puis en ouvre une nouvelle. Il n'y a rien à régler, l'option vient avec l'application.

- **Aucune donnée biométrique** n'arrive jusqu'à Cairn. Le téléphone garde le visage ou l'empreinte, et une clé privée (WebAuthn, « passkey »). Cairn garde la
  clé publique, le nom de l'appareil et les dates. Le code de verrouillage du téléphone marche aussi : qui le connaît peut ouvrir l'application.
- **Pour l'activer**, il faut s'être connecté depuis moins de 30 minutes, ou retaper son mot de passe. Le client reste reconnu sans code de double
  authentification : il faut à la fois le téléphone et son propriétaire.
- **Seulement dans l'application installée**, sur iPhone, iPad et Android : le navigateur ne le propose pas. C'est un choix d'affichage, pas une protection.
- **Connexion externe** : elle est redemandée tous les 30 jours sur chaque téléphone, car Cairn n'apprend pas qu'un compte y a été fermé. Si « Redemander
  après N heures » est réglé, cette ouverture n'est pas proposée. Pour couper quelqu'un tout de suite, retire son accès.
- **Ce qui l'arrête** : un mot de passe ou une double authentification changés ailleurs, « Fermer toutes les autres » sessions, la connexion externe retirée, ou le
  bouton « Retirer » de la page. Se déconnecter ne l'arrête pas. Quand c'est toi qui changes le mot de passe, une connexion normale la rétablit.
- **Changer l'adresse** de l'espace client oblige à la réactiver : la clé ne sert que pour une adresse. Il faut aussi HTTPS.

## Double authentification

Chaque client peut l'activer dans « Mon compte », avec une application d'authentification. Un code est alors demandé après le mot de passe, et
dix codes de secours à usage unique servent si le téléphone est perdu.

- Elle protège la connexion par mot de passe. Une connexion externe n'en demande pas : son service a ses propres règles.
- L'espace client chiffre ce secret avec la clé qu'il partage avec la console (plus bas : `portal.key` ou `CAIRN_PORTAL_KEY`). Il ne crée pas
  cette clé lui-même : tant qu'elle manque, « Mon compte » dit que la double authentification n'est pas disponible.
- **La rendre obligatoire** : coche « Exiger la double authentification » dans les réglages de l'espace client. Un client entré avec son mot de
  passe ne voit alors que la page qui l'active, même s'il était déjà connecté, et ne peut plus la retirer. Les connexions externes ne sont pas
  concernées, et les jetons d'API déjà créés continuent de marcher. Si l'espace client ne peut pas lire la clé partagée, ces clients voient
  « Service indisponible » et la raison est dans ses journaux : vérifie la clé avant de cocher.
- Un client sans téléphone ni code de secours te contacte. Vérifie que c'est bien lui, puis clique sur « Retirer la double authentification »
  sur sa fiche. Son mot de passe ne change pas, ses sessions se ferment.
- Clé perdue ou changée : les codes de l'application ne passent plus, les codes de secours si.
- Une version de Cairn plus ancienne ne la connaît pas et ne demande que le mot de passe : à savoir avant un retour en arrière.

## Apparence

Dans **Réglages > Espace client**, choisis un thème (Granit, Clarté, Forêt ou Arcade) et l'affichage de départ : comme l'appareil du
client, clair ou sombre. Chaque client peut en choisir un autre dans « Mon compte », pour son appareil.
Le nom, le logo et la couleur viennent de **Réglages > Configuration > Apparence** ([DISTRIBUTION.md](DISTRIBUTION.md)). La couleur est
ajustée aux fonds du thème pour rester lisible ; sans couleur choisie, chaque thème a la sienne.
Une [distribution](DISTRIBUTION.md#lespace-client) peut apporter le thème, l'affichage et les liens utiles.

### Ajouter un thème

Un thème est un fichier JSON de couleurs, jamais du CSS. Dans **Réglages > Espace client > Thèmes ajoutés**, télécharge Clarté, Forêt ou Arcade,
change `id`, `label` et les couleurs, puis envoie le fichier. Il apparaît ensuite dans le choix du thème.

| Champ | Rôle |
|---|---|
| `id` | nom court unique ; envoyer un thème de même `id` remplace l'ancien |
| `label`, `description` | ce que montre la console : 30 et 120 caractères au plus |
| `accent` | couleur utilisée si l'hébergeur n'en a pas choisi dans Apparence |
| `corners` | arrondi des cartes, de 0 à 16 pixels |
| `light`, `dark` | les treize couleurs de chaque affichage, comme `#2b59c3` : menu (`rail`, `rail-active`), fonds (`bg`, `surface`, `surface-2`, `field`, `track`, `hover`), traits (`border`, `border-strong`), textes (`text`, `text-2`, `muted`) |

- Un texte trop pâle est refusé, avec les deux couleurs en cause : 4,5 de contraste pour les textes et 3 pour le bord des champs.
- Vingt thèmes ajoutés au plus. Celui qui est utilisé ne se retire pas.
- Une [extension](EXTENSION-SDK.md#apporter-un-thème) peut en proposer. L'ajouter le copie ici : il reste si l'extension est éteinte, et ne change que si tu cliques sur « Mettre à jour ».
- Un Cairn plus ancien ne connaît pas les thèmes ajoutés et montre Granit.

## Pages ajoutées par des extensions

Une extension qui demande la permission `portal:page` ajoute une page au menu, et six autres en dessous au plus. La console les prépare toutes les 15 minutes
environ, et après chaque nouvelle lecture de l'inventaire ; la date est en bas de la page.

- Pour chaque client, la console lance le programme une fois de plus, à part. Il ne reçoit que ce que ce client voit déjà et n'a accès ni à
  l'inventaire, ni aux données enregistrées pour d'autres clients, ni aux alertes. Il s'arrête ensuite.
- L'espace client lit seulement la page enregistrée pour le client affiché. Il ne lance aucune extension et ne lui parle pas.
- Avec la permission `portal:form`, la page peut contenir des formulaires. L'espace client dépose l'envoi dans la base (`portal_entries`), et la
  console le donne à l'extension en une seconde environ. Ce qui a été écrit est effacé dès la réponse ; la réponse disparaît après 24 heures.
  Une extension peut y proposer le redémarrage du serveur de ce client : l'équipe l'approuve, ou un administrateur l'a permis d'avance.
  Chaque envoi est dans le journal d'audit (`client.form`), sans son contenu. Si la console est arrêtée, l'envoi attend 10 minutes puis est abandonné.
- Seuls les clients qui ont un accès ont une page. Un collaborateur n'en voit aucune au départ. Si l'extension le permet, le titulaire peut lui donner, dans
  « Mes collaborateurs », le droit de voir ses pages et celui d'envoyer ses formulaires. Il faut qu'il ait accès à tous les services : la page parle du client entier.
- Avec la permission `portal:notify`, une extension ajoute des lignes à « Mes notifications ». Elles partent par e-mail ou sur le téléphone selon ce que
  chaque personne a choisi, et restent 30 jours. L'éteindre les retire.
- Éteindre, révoquer ou désinstaller l'extension retire ses pages en quelques secondes. Une page qui n'a pas pu être refaite depuis 24 heures
  disparaît aussi. Les échecs sont dans le journal de l'extension.

## Mettre à jour un espace client déjà installé

1. Mets à jour la console et démarre-la une fois : elle prépare `portal_index`, ce que l'espace client lit de l'inventaire.
2. Mets à jour l'espace client.
3. Relance `deploy/mongo-portal.js` : le compte réduit reçoit la lecture de `portal_index`, de `portal_pages`, de `portal_notices` et de `portal_usage`, l'usage de `portal_sessions`, de `portal_entries`, de `portal_events`, de `portal_requests` et de `portal_handovers`,
   et perd la lecture des inventaires entiers.
   Si tu as aussi lancé `deploy/mongo-console.js` ([MONGODB.md](MONGODB.md)), relance-le avant de mettre à jour la console : elle écrit dans `portal_notices`.

**Depuis la v0.1.0** : l'espace client refuse maintenant de démarrer avec des réglages dangereux ([la liste](#ce-que-cairn-refuse-en-production)).
Vérifie-les avant de le mettre à jour. La console enregistre aussi un document par client. Relance le script de l'étape 3 : il permet aussi les formulaires, les redémarrages et les mesures des serveurs.

Sans l'étape 3, l'espace client marche encore, mais son compte lit toujours l'inventaire de tous les clients. Les pages d'extensions et
les mesures des serveurs manquent alors si `portal_pages` et `portal_usage` n'étaient pas permis, et un redémarrage déconnecte les clients si `portal_sessions` ne l'était pas. Le journal
de `cairn portal` le dit. Les demandes, les cessions et les formulaires d'extensions donnent une erreur : relance le script avant
de les permettre.

**Revenir en arrière** : relance le `deploy/mongo-portal.js` de la version que tu remets, avant de la démarrer. Restaurer une sauvegarde ne
change pas ces droits, et une version publiée après la v0.1.0, ouverte au réseau, refuse de démarrer si le compte en a plus qu'elle n'en connaît. Depuis la v0.2.0, une collection `portal_…` ajoutée par une version plus récente ne la bloque plus. Aucune donnée n'est perdue.

## Isolation

- Le compte MongoDB de l'espace client ne lit pas l'inventaire. À chaque lecture, la console enregistre à part (`portal_index`) les services de
  chaque client, sans machine, adresse privée, lieu de stockage, tunnel ni adresse e-mail en clair. Chaque client a son
  document, et une page ne charge que celui du client connecté : une erreur dans une page ne peut pas montrer ce qui n'a pas été lu.
  Le compte MongoDB, lui, peut lire tous ces documents : MongoDB n'a pas de droit par document.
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

OpenID Connect (Google, Microsoft, Keycloak, Authentik…). Un service OAuth2 sans OpenID Connect, comme Discord, s'ajoute s'il est
[décrit par une extension](EXTENSION-SDK.md#décrire-un-fournisseur-de-connexion) : la même page le propose alors. Ton propre site peut aussi connecter ses clients : voir plus bas.

1. Chez le fournisseur, crée une application web avec l'adresse de retour `https://clients.example.com/connexion/externe/NOM/retour`.
2. Dans **Réglages > Espace client**, ajoute-le avec le même NOM, son adresse, l'identifiant et le secret. Cairn vérifie l'adresse avant d'enregistrer.

Une connexion externe s'ouvre par une invitation, ou se lie depuis « Mon compte ». L'option « Reconnaître les clients par leur adresse »
ouvre aussi l'accès sans invitation, si le fournisseur certifie l'adresse et si un seul client l'a. Une adresse identique ne suffit
jamais à entrer dans un compte qui existe déjà.

Adresses à donner : `https://accounts.google.com` pour Google, `https://login.microsoftonline.com/IDENTIFIANT/v2.0` pour Microsoft, où IDENTIFIANT est celui
de ton organisation (« ID de l'annuaire » dans Entra) ou `9188040d-6c67-4c5b-b112-36a304b66dad` pour les comptes Microsoft personnels. Les adresses communes de Microsoft
(`common`, `organizations`) sont refusées : elles laisseraient entrer n'importe quelle organisation. Microsoft ne certifie pas les adresses e-mail : passe par une invitation ou par « Mon compte ».

**Déconnexion, facultative.** Si ton fournisseur sait prévenir les applications (« back-channel logout » : Keycloak, par exemple), donne-lui
`https://clients.example.com/connexion/externe/NOM/deconnexion`. Quand un client se déconnecte chez lui, les sessions qu'il avait ouvertes ici
se ferment. Son serveur doit pouvoir joindre l'espace client. Une session ouverte avec le mot de passe reste ouverte.

**Rester d'accord avec le fournisseur.** Dans **Réglages > Espace client > Régler un fournisseur**. Tout est désactivé au départ.

| Réglage | Effet |
| --- | --- |
| Suivre le nom et l'adresse e-mail | À chaque connexion, le compte reprend ceux du fournisseur ou de ton site. L'adresse ne change que si elle est vérifiée, libre, et si le compte avait déjà celle du fournisseur : une connexion personnelle liée à un compte d'entreprise n'en change pas l'adresse. |
| Groupe demandé | Seuls ses membres entrent par ce fournisseur (OpenID Connect seulement). Changer le groupe ferme les sessions déjà ouvertes par lui. |
| Champ des groupes | `groups` par défaut, ou un chemin comme `realm_access.roles`. Le fournisseur doit le mettre dans son jeton ou dans « userinfo » : chez Keycloak, ajoute un « mapper » de groupes. Microsoft donne des identifiants, pas des noms. |
| Redemander après N heures | La session se ferme et repasse par le fournisseur. Quelqu'un retiré chez lui perd donc l'accès au plus tard à ce moment. Sans ce réglage, une session dure 12 heures au plus. |
| Nouveau secret client | Remplace l'ancien sans retirer le fournisseur. |

Un groupe ne donne aucun droit dans Cairn : il ne fait que fermer la porte. Il ne concerne ni le mot de passe, ni les jetons d'API d'un client.
Pour couper tout accès, retire-le sur la fiche du client.

### Depuis ton propre site

Pour un site où tes clients ont déjà un compte, comme ClientXCMS ou WHMCS, et qui n'est pas un fournisseur OpenID Connect. Le client
connecté sur ton site entre dans l'espace client sans second mot de passe ni invitation.

```
Navigateur                    Espace client                       Ton site
  | 1. « Continuer avec… »          |                                 |
  |-------------------------------->|                                 |
  | 2. renvoi avec un « state », gardé aussi dans un cookie           |
  |------------------------------------------------------------------>|
  |                                 | 3. son serveur : state, numéro  |
  |                                 |<--- du client, clé secrète -----|
  |                                 | 4. lien valable 60 s, une fois  |
  |                                 |-------------------------------->|
  | 5. suit le lien, avec le cookie |                                 |
  |-------------------------------->| connecté                        |
```

1. Dans **Réglages > Espace client > Connecter les clients depuis ton site**, donne l'adresse de la page de ton site et la facturation dont il
   donne les numéros de client. Cairn crée la clé et l'affiche une fois : mets-la dans les réglages du serveur de ton site.
2. Écris cette page sur ton site. Elle demande que le client soit connecté (double authentification comprise) et que son adresse soit confirmée.
   - Sans `state` dans l'adresse, elle renvoie vers `https://clients.example.com/connexion/externe/NOM`. C'est aussi l'adresse de tes boutons.
   - Avec un `state`, son **serveur** demande le lien, puis y renvoie le navigateur :

   ```sh
   curl -X POST https://clients.example.com/connexion/externe/NOM/lien \
     -H "Authorization: Bearer $CLE" -H "Content-Type: application/json" \
     -d '{"state": "…", "customer_id": "42", "email": "client@example.net", "email_verified": true, "name": "Camille Martin"}'
   # {"url": "https://clients.example.com/connexion/externe/NOM/retour?code=…&state=…"}
   ```

   N'accepte qu'une réponse qui commence par l'adresse de ton espace client. `customer_id` est un texte.

| Réponse | Sens |
| --- | --- |
| 401 | Nom ou clé inconnus |
| 403 | Adresse non confirmée (`email_verified`) |
| 409 | `state` inconnu, déjà servi ou vieux de plus de 10 minutes : recommencer depuis l'espace client |
| 400, 422 | Demande mal formée |
| 503 | Espace client fermé ou base injoignable |

- Le client est reconnu par son **numéro** dans la facturation, jamais par son adresse. Un client tout neuf attend la prochaine lecture de
  l'inventaire (15 minutes par défaut).
- Si un compte de l'espace client a déjà son adresse, il se connecte une fois avec son mot de passe et lie le site dans « Mon compte ».
  S'il n'a pas de mot de passe, il te contacte : donne-lui-en un depuis sa fiche.
- Un accès que tu as retiré ne revient pas par ce chemin.
- Un lien ouvert dans un autre navigateur ne marche pas.
- Qui a la clé peut entrer comme n'importe quel client : garde-la sur le serveur, en https. Pour la changer, coche **Créer une nouvelle clé** dans
  « Régler un fournisseur » : l'ancienne cesse de marcher aussitôt, les comptes liés et les sessions le restent.
- Se déconnecter du site ne ferme pas l'espace client.

**Ton site change d'adresse.** Ne le retire pas : un compte est lié à l'adresse du site, et ses clients n'ont souvent pas de mot de passe ici.
Dans **Régler un fournisseur**, donne la nouvelle adresse et confirme que c'est le même site, avec les mêmes numéros de client. Les comptes liés, les
sessions et la clé restent. Cairn ne le devine jamais : un autre site qui numérote autrement ouvrirait les comptes de tes clients à d'autres.
Si quelqu'un d'autre garde l'ancien serveur, crée aussi une nouvelle clé.

Site déjà retiré ? Ajoute-le avec le même nom court, la même facturation et son **ancienne adresse** (la première, si elle a changé plusieurs fois).
Cairn la donne au moment du retrait et la garde dans l'historique. Les comptes créés ou liés entre-temps à la nouvelle adresse sont alors à relier à la main.
L'adresse d'un fournisseur OpenID Connect ne se change pas ainsi. Mets à jour la console et l'espace client ensemble : une version plus ancienne ignore ce réglage.

Les secrets sont chiffrés avec une clé propre à l'espace client : `portal.key` à côté de `cairn.json`, ou `CAIRN_PORTAL_KEY`
(`openssl rand -base64 32`). La console et l'espace client doivent avoir la même. `cairn.key` ne doit pas être donnée à l'espace client.

## API client

Le client crée ses jetons dans « Mon compte ». Un jeton appartient à un accès, dure 365 jours au plus et n'ouvre que ce qui est coché. Un
jeton déjà créé ne gagne aucun droit nouveau.

```sh
curl -H "Authorization: Bearer cairnc_..." https://clients.example.com/api/v1/services
```

| Route | Droit |
| --- | --- |
| `GET /api/v1/services`, `GET /api/v1/services/{id}` | Services |
| `GET /api/v1/statistics` | Statistiques |
| `GET /api/v1/services/{id}/usage?period=24h`, `7d`, `30d` ou `1y` | Statistiques |
| `GET /api/v1/backups` | Sauvegardes. `id` est absent quand le client ne peut rien faire de la sauvegarde |
| `GET /api/v1/protections` | Protections |
| `GET /api/v1/incidents` | Incidents et maintenances qui touchent ses services, si tu l'as permis. Droit `services` |
| `GET /api/v1/history?service={id}` | Historique, si tu l'as permis. `service` est facultatif |
| `GET /api/v1/notifications` | Tous, limité à ce que le jeton ouvre. Sans `at` quand la date est inconnue |
| `POST /api/v1/services/{id}/restart` | Redémarrer les serveurs, si tu l'as permis |
| `POST /api/v1/services/{id}/backups` | Créer des sauvegardes, si tu l'as permis |
| `POST /api/v1/services/{id}/backups/{sauvegarde}/download` | Télécharger des sauvegardes, si tu l'as permis. L'action donne ensuite `url` et `url_until` |
| `POST /api/v1/services/{id}/backups/{sauvegarde}/protect`, `…/unprotect` | Créer des sauvegardes, si tu l'as permis. La liste donne `protected` |
| `POST /api/v1/services/{id}/backups/{sauvegarde}/restore` | Restaurer des sauvegardes, si tu l'as permis. Envoie `{"confirm": true}` |
| `GET /api/v1/pages`, `GET /api/v1/pages/{extension}` | Pages supplémentaires, jeton du titulaire seulement, même si un collaborateur voit ces pages. `pages` liste les autres pages d'une extension : ajoute `?path=` pour en lire une ou envoyer son formulaire |
| `POST /api/v1/pages/{extension}/forms/{formulaire}` | Pages supplémentaires, jeton du titulaire seulement |
| `GET /api/v1/actions/{id}` | Celui de l'action demandée. Gardée 24 heures |

Un `POST` répond 202 sans attendre la fin : `data.id` et l'en-tête `Location` donnent l'action à suivre. `state` vaut `waiting`, `running`,
`done` ou `failed`, `message` est le texte à montrer, et `fields` les champs refusés par l'extension.

Pour un formulaire, lis d'abord la page, puis renvoie la version reçue dans `versions` :

```sh
curl -X POST -H "Authorization: Bearer cairnc_..." -d '{"version": "f7f979588ef8cfe0", "values": {"message": "Bonjour"}, "confirm": true}' \
  https://clients.example.com/api/v1/pages/org.exemple.contact/forms/contact
```

`confirm` donne l'accord que le formulaire demande. Une case à cocher prend un booléen. La réponse est 409 si la page a changé, 422 avec
`error.fields` si une valeur ne va pas. Un champ caché n'apparaît pas et ne peut pas être envoyé.

Réponse : `{"data": …, "meta": {"collected_at", "partial", "unavailable"}}`. `unavailable` cite ce que Cairn ne mesure pas.
Un service relié à un serveur donne aussi `server.panel_url`, si l'hébergeur a rempli l'adresse du panel.
Erreur : `{"error": {"code", "message"}}`, avec 400, 401, 403, 404, 405, 409, 422, 429 ou 503. Limite : 5 appels par seconde et par jeton, 30 d'un coup.

## Limites

- Les e-mails sont en texte simple, en français ou en anglais, sans modèle à personnaliser.
- Un seul `cairn portal` par adresse publique : une connexion externe en cours et les messages d'une page à l'autre restent en mémoire.
- La connexion externe des clients et celle de l'équipe (INSTALL.md) se règlent à part, même chez un seul fournisseur.
- Un VPS : le client ne peut ni créer, ni télécharger, ni restaurer ses sauvegardes, et Cairn ne le suspend pas ([plus haut](#vps-proxmox)).
