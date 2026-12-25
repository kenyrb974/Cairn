# Tickets de support

La page **Tickets** (`/support/tickets`) réunit les demandes ouvertes dans ClientXCMS et sur Discord. Chaque ticket montre
la conversation et, quand le client est connu, ses services. Cairn lit seulement : pour répondre, un bouton ouvre le ticket
dans son système d'origine. ClientXCMS et Discord sont facultatifs, ensemble ou séparément.

## Qui les voit

La permission est `tickets`, donnée aux rôles CEO, Staff et Administrateur. Les comptables et les techniciens n'y ont pas accès.
Un ticket contient des mots privés d'un client : il est lu quand une page le demande, gardé une minute en mémoire au plus, et
**jamais enregistré** par Cairn. Il n'entre ni dans l'inventaire, ni dans les extensions, ni dans l'API, ni dans l'espace client.
Seul le nombre de tickets ouverts d'une source Discord est enregistré avec l'inventaire.

Toute personne qui a cette permission lit tous les tickets, même ceux d'un salon Discord ou d'un service ClientXCMS qu'elle ne
voit pas là-bas.

## ClientXCMS

Ajoute à la clé d'API les droits `tickets:index` et `tickets:show`. L'administrateur à qui appartient la clé doit aussi pouvoir
gérer les tickets. Sans ces droits, le reste de la lecture continue et la page Tickets dit ce qui manque.

- Sont lus : tous les tickets ouverts ou répondus (500 au plus) et les 50 derniers fermés.
- Le client et le service viennent de ClientXCMS. Le service n'est affiché que s'il appartient bien à ce client.
- Les commentaires internes de l'équipe et le contenu des pièces jointes ne sont pas lus.
- Le bouton « Répondre » suppose l'adresse d'administration par défaut, `/admin`. Si `ADMIN_PREFIX` a été changé dans
  ClientXCMS, ce lien ne mène pas au ticket.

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
