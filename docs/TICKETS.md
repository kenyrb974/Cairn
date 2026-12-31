# Tickets de support

La page **Tickets** (`/support/tickets`) réunit les demandes ouvertes dans ClientXCMS, dans Paymenter, dans FOSSBilling et sur Discord. Chaque ticket montre
la conversation et, quand le client est connu, ses services. Cairn lit seulement : pour répondre, un bouton ouvre le ticket
dans son système d'origine. Chacun est facultatif.

## Qui les voit

La permission est `tickets`, donnée aux rôles CEO, Staff et Administrateur. Les comptables et les techniciens n'y ont pas accès.
Un ticket contient des mots privés d'un client : il est lu quand une page le demande, gardé une minute en mémoire au plus, et
**jamais enregistré** par Cairn. Il n'entre ni dans l'inventaire, ni dans les extensions, ni dans l'API. L'espace client peut montrer
au titulaire la liste des siens, sans les messages ([plus bas](#montrer-ses-tickets-à-un-client)).
Seul le nombre de tickets ouverts d'une source Discord est enregistré avec l'inventaire.

Toute personne qui a cette permission lit tous les tickets, même ceux d'un salon Discord ou d'un service ClientXCMS qu'elle ne
voit pas là-bas.

## Ce que Cairn sait déjà

Sous la conversation, Cairn réunit ce qui peut expliquer la demande, sans IA et dans la limite de ton rôle :

- incident ou maintenance, en cours ou prévu, sur la machine qui porte le service ;
- service ou serveur suspendu, échéance dépassée, node en maintenance, VPS arrêté ;
- anomalies de ce service et de son serveur, sauvegardes en retard comprises ;
- processeur, mémoire ou disque à 90 % ou plus de la formule, à la dernière mesure ;
- [arrêts sans demande](PERFORMANCES.md#arrêts-et-redémarrages) depuis sept jours ;
- redémarrages, suspensions et réactivations faits par Cairn depuis sept jours ;
- [procédures](PROCEDURES.md) qui répondent à une de ces anomalies, ou qui ont des mots en commun avec le titre du ticket.

Si le ticket ne dit pas de quel service il s'agit, Cairn regarde ceux du client (20 au plus) et l'écrit. Sans client relié, il n'affiche rien.
Rien n'est enregistré : la liste est refaite à chaque ouverture.

**Préparer une réponse avec l'IA** apparaît si l'[assistant](ASSISTANT.md) est allumé et si ton rôle le permet. Cairn y joint la conversation et
la liste ci-dessus, masquées. Tu relis le texte exact, tu confirmes l'envoi, puis tu reçois un brouillon à corriger et à copier toi-même dans le ticket :
Cairn n'écrit jamais à un client. Les pièces jointes ne sont pas lues.

## ClientXCMS

Ajoute à la clé d'API les droits `tickets:index` et `tickets:show`. L'administrateur à qui appartient la clé doit aussi pouvoir
gérer les tickets. Sans ces droits, le reste de la lecture continue et la page Tickets dit ce qui manque.

- Sont lus : tous les tickets ouverts ou répondus (500 au plus) et les 50 derniers fermés.
- Le client et le service viennent de ClientXCMS. Le service n'est affiché que s'il appartient bien à ce client.
- Les commentaires internes de l'équipe et le contenu des pièces jointes ne sont pas lus.
- Le bouton « Répondre » suppose l'adresse d'administration par défaut, `/admin`. Si `ADMIN_PREFIX` a été changé dans
  ClientXCMS, ce lien ne mène pas au ticket.

## Paymenter

Ajoute à la clé d'API les droits View Tickets et View Ticket Messages. View Users, déjà nécessaire au reste, donne le nom des auteurs.

- Sont lus : tous les tickets ouverts ou répondus (500 au plus) et les 50 derniers fermés, avec les 100 derniers messages.
- L'API ne dit pas de quel service parle un ticket : Cairn montre tous ceux du client.
- Le contenu des pièces jointes n'est pas lu.

## FOSSBilling

Donne au groupe du compte qui porte la clé le droit de voir le support (`support.view`).

- Sont lus : les tickets ouverts et en attente (500 au plus de chaque) et les 50 derniers fermés, avec les 100 derniers messages.
- « En attente » (`on_hold`) veut dire que l'équipe a répondu en dernier. Le service vient de la commande choisie par le client.
- Les notes internes et le contenu des pièces jointes ne sont pas lus.
- Le bouton « Répondre » suppose l'adresse d'administration par défaut, `/admin`.

## Discord

Cairn ne dépend pas du bot qui ouvre les tickets. Il lit avec son propre bot :

1. Crée une application sur le portail développeur de Discord. Dans la page Bot, active **Message Content Intent** et copie le jeton.
2. Invite ce bot sur ton serveur, sans droit particulier.
3. Dans les catégories de tickets, donne-lui « Voir les salons » et « Voir les anciens messages ». Ajoute « Gérer les fils » si tes
   tickets sont des fils privés.
4. Dans Cairn : Réglages, Configuration, Systèmes, Discord. Colle le jeton, l'identifiant du serveur et ceux des catégories.

Est un ticket : un salon texte d'une catégorie choisie où au moins une personne a été ajoutée nommément, ou un fil actif d'un
salon choisi. Un salon où personne n'est ajouté nommément (ouverture des tickets, règles, journaux) est ignoré.

Limites :

- Discord ne dit pas qui doit répondre : ces tickets sont « Ouverts », jamais « À répondre ».
- Un ticket supprimé ou archivé sur Discord disparaît de Cairn. Les 100 derniers messages sont affichés, 300 tickets au plus.
- Si ton bot déplace les tickets fermés dans une autre catégorie, ne la choisis pas : ils seraient montrés comme ouverts.

## Relier un compte Discord à un client

Discord ne connaît pas tes clients, et Cairn ne devine pas à partir d'un pseudo. Sur la page du ticket, choisis le client : le
lien vaut pour tous les tickets de ce compte Discord. Quand plusieurs personnes ont été ajoutées au salon, ou pour un fil, Cairn
ne sait pas qui demande : le lien ne vaut alors que pour ce ticket. Les liens sont inscrits dans l'historique et se retirent au même endroit.

## Montrer ses tickets à un client

Désactivé au départ. Dans **Réglages > Espace client**, remplis « Page où tes clients écrivent un ticket » : pour Paymenter, c'est sa page `/tickets` ; pour FOSSBilling, sa page `/support` ; pour ClientXCMS, c'est
`https://ton-site/client/support`. L'espace client gagne alors la page « Mes tickets ».

- Elle montre le titre, l'état, le service et la date de chaque ticket, avec un lien pour lire et répondre dans ClientXCMS. Une réponse de
  l'équipe apparaît aussi dans « Mes notifications ». Aucun e-mail ne part de Cairn : ClientXCMS les envoie déjà.
- Seul le titulaire y a accès : ni ses collaborateurs, ni un jeton d'API.
- La console prépare cette liste toutes les cinq minutes dans `portal_tickets`, 50 tickets au plus par client. Elle s'efface une heure après
  la dernière lecture réussie, ou dès que tu vides le champ. Elle n'est pas dans les sauvegardes de Cairn. Les messages n'y sont jamais.
- Seulement pour un système qui connaît lui-même ses clients. Les tickets Discord ne sont pas montrés : le client y est choisi à la main,
  et une erreur montrerait à l'un les mots d'un autre.
- Relance `deploy/mongo-portal.js` avant de remplir ce champ : l'espace client doit pouvoir lire cette nouvelle collection.
