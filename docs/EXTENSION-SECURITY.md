# Sécurité des extensions

Une extension est du code écrit par quelqu'un d'autre. Cairn part du principe qu'elle peut être hostile, mal écrite ou remplacée.

## Ce qu'elle ne reçoit jamais

La base MongoDB, les jetons des systèmes connectés, `cairn.env`, `cairn.key`, la lecture de la comptabilité, les comptes, les sessions, les jetons d'API,
les réglages et les données d'une autre extension, le socket Docker, les droits root. Aucune permission ne les donne.
Elle ne peut rien modifier par Cairn dans les systèmes qu'il connaît déjà. Avec `servers:restart` et `servers:backups`, elle exécute les ordres de Cairn sur les seuls serveurs qu'elle apporte. Avec `actions:propose`, elle peut seulement demander à une personne de suspendre, réactiver, redémarrer ou sauvegarder. Un administrateur peut permettre d'avance les redémarrages et les sauvegardes : c'est alors Cairn qui les fait, comme d'habitude.

## Les barrières

1. **À l'installation.** Archive de 64 Mio et 256 Mio dépliée au plus, 5 000 fichiers ; chemins qui sortent du dossier, liens, fichiers spéciaux et doublons refusés. Somme de contrôle et signature Ed25519 vérifiées. Une mise à jour doit être signée par la même clé.
2. **À l'approbation.** L'administrateur voit chaque permission en une phrase et accepte tout, pour cette version. Une version qui en demande plus attend un nouvel accord.
3. **Au lancement.** Les fichiers sont comparés à ceux qui ont été installés ; s'ils ont changé, rien ne démarre. L'environnement est vide des variables de Cairn.
4. **Pendant qu'elle tourne**, sous Linux :
   - Landlock : lecture de son dossier et de l'interpréteur, aucune écriture ;
   - seccomp : pas de réseau, pas d'autre programme, pas de signal ni d'inspection d'un autre processus ;
   - sous Windows, un AppContainer neuf pour chaque programme lancé, sans aucun droit, pour les mêmes effets ;
   - limites de mémoire, de processeur et de fichiers ouverts. Elle s'arrête avec Cairn.
5. **À chaque demande.** Jeton propre à ce démarrage, puis permission. Le nombre de demandes et leur taille sont limités.
6. **Vers l'extérieur.** Cairn fait la requête et contrôle l'adresse réellement jointe : un nom public ne peut pas mener au réseau interne, et l'adresse des métadonnées des hébergeurs est toujours refusée.
7. **À l'affichage.** Elle rend du texte, jamais du HTML. La console n'exécute aucun script.
8. **Pour les personnes.** Une page ou une réponse d'API n'est montrée qu'à qui peut déjà lire les mêmes domaines.
9. **Avant une action proposée.** Seuls ceux qui ont déjà le droit de faire l'action voient la demande. Approuver, c'est faire l'action soi-même : plan relu, identifiant retapé, journal d'audit. Permise d'avance, l'action passe par la même file, avec un nombre par heure et une pause de cinq minutes par serveur ; l'autorisation est relue juste avant. Un client ne peut viser que son serveur, en envoyant un formulaire ou par ce qu'il y a programmé ; le lien entre le client, le service et le serveur est vérifié à chaque demande.
10. **Entre les clients.** La page de l'espace client est préparée par un programme lancé pour un seul client, qui ne reçoit que ses données et perd toutes les permissions sauf `network:...`. Avec `portal:form`, il garde un stockage limité aux clés de ce client. Un formulaire passe par la base : l'espace client l'y dépose, la console le relit, le contrôle avec la page de ce client et le donne une seule fois au programme. La page est enregistrée sous ce client par Cairn, jamais d'après ce que répond l'extension. Un collaborateur ne la voit que si l'extension le permet, que le titulaire lui en a donné le droit et qu'il a accès à tous les services ; ses droits sont relus à chaque envoi.
11. **Pour les messages d'autres logiciels.** Une adresse n'existe que si un administrateur la crée. Son secret de 256 bits n'est gardé que sous forme d'empreinte ; adresse fausse, fermée ou inconnue donnent la même réponse. Taille et débit sont limités.
12. **Entre extensions.** Un événement n'arrive qu'à une extension qui peut lire au moins les mêmes domaines que celle qui l'envoie, à la mise en file et encore à la livraison.
13. **Pendant un travail long.** Il tourne dans le même programme isolé, sans permission de plus. Un à la fois par extension, trois en tout, 20 en attente, 2 heures au plus : les opérations de Cairn gardent leurs places. Une extension ne voit et n'arrête que les siens.
14. **Avant un ordre sur un serveur qu'elle apporte.** Le chemin est celui d'un panel : droit de la personne ou du client relu, serveur réservé, intention écrite avant, ordre donné une fois. La permission est relue à chaque ordre. L'adresse de téléchargement donnée à un client doit être chez un hôte approuvé.
15. **Avant de prévenir un client.** L'extension donne un texte, jamais une adresse ni un canal : elle n'apprend pas si le client l'a reçu. Texte simple, liens vers l'espace client seulement, 20 par jour et par client. Le client garde le choix de ses e-mails et de son téléphone.
16. **Avant de tester un serveur.** L'extension nomme un serveur de tes panels et un de ses ports, jamais une adresse. Un client n'atteint que le serveur qui est à lui seul. La machine de Cairn, les adresses locales et les serveurs apportés par une extension sont refusés, le nombre d'essais est limité, et la réponse ne contient aucune adresse.
17. **Avant de recevoir la clé d'un autre hébergeur.** Une extension peut seulement placer le formulaire de Cairn dans sa page. L'espace client le dessine, le reçoit et chiffre l'accès avec sa propre clé, sans passer par la file des formulaires d'extensions. L'extension apprend qu'une demande existe, jamais l'adresse ni la clé. Le service est relu à l'envoi : il doit être au client et toujours demandé par la page. Rien n'est copié sans une personne de l'équipe.

Révoquer (`cairn extensions revoke`, ou le bouton) annule le jeton tout de suite puis arrête le programme. Depuis la ligne de commande, `cairn web` le voit en deux secondes.

## Ce qui reste possible

- **Une demande peut mentir.** Le motif est écrit par l'extension : vérifie-le avant d'approuver. Le plan, lui, est relu par Cairn dans tes systèmes.
- **Une extension approuvée peut mal se servir de ce que tu lui donnes.** Avec `inventory:customers` et un `network:...`, elle peut envoyer la liste des clients à ce nom. La console marque ces permissions « Sensible ».
- **Le secret d'un webhook est dans son adresse** : un reverse proxy peut l'écrire dans son journal. Change l'adresse si elle a pu être lue, et préfère une extension qui vérifie la signature des messages.
- **Pour ses propres serveurs, Cairn ne sait que ce qu'elle lui dit** : un état faux donne un redémarrage annoncé à tort. Le journal d'audit garde la demande, pas une preuve venue d'ailleurs.
- **Avec `payments:provide`, elle écrit dans ton livre des recettes** ce qu'elle dit avoir encaissé, et le livre ne s'efface pas : une erreur se corrige par une annulation. Cairn vérifie la forme, la date, la monnaie et le montant (un million d'euros au plus), pas que l'argent est arrivé. Compare avec ta banque.
- **Une signature ne dit pas que le code est honnête**, seulement qu'il vient de la même clé.
- **Une faille du noyau Linux** pourrait contourner l'isolation. Garde le système à jour.
- **Sous Windows**, une extension lit aussi ce que Windows ouvre à toutes les applications, dont « Program Files » : n'y range ni `cairn.json`, ni un fichier de secrets. Un dossier de ton choix (`C:\cairn`) lui est fermé.
  C'est le service du pare-feu Windows qui lui coupe le réseau : s'il est arrêté, Cairn refuse de la lancer.
- **Avec `allow_unconfined`**, là où l'isolation manque (Landlock ou AppContainer), une extension peut lire tout ce que lit le compte de Cairn, réseau compris. Ne le fais qu'avec du code que tu as lu.
- **Le compte qui lance Cairn** possède le dossier des extensions : qui a ce compte a déjà tout Cairn.
- Les pages d'extension de la console sont pour ton équipe : elles ne sont pas filtrées par client. Seule la page `portal:page` va aux clients.
- **Ce qu'un client envoie n'est pas sûr**, même contrôlé : une extension qui s'en sert dans son programme principal doit le traiter comme un texte écrit par un inconnu.
- **Avec `portal:page` et un `network:...`**, l'extension peut envoyer les données d'un client à ce nom et afficher ce qu'il répond : l'isolation entre clients dépend alors aussi de ce service. Sans isolation (`allow_unconfined`), le programme pourrait aussi lire ailleurs sur la machine.
- L'isolation a été essayée sous Linux amd64, dont dans un conteneur Docker sans droits et en lecture seule. Elle a aussi été vérifiée sous l'unité systemd fournie (Debian 13, noyau 6.12, amd64). Pas encore sous arm64. Sous Windows, elle n'a été essayée que sur Windows Server 2025, par les tests automatiques de GitHub : fichiers, réseau, autres programmes, registre, Python et Node. Pas encore sur un poste Windows 10 ou 11, ni avec Cairn lancé comme service.
- **Avec `portal:notify`, elle écrit à tes clients en ton nom.** Cairn borne la longueur et le nombre, pas le sens : un texte trompeur reste possible, et la ligne ne nomme pas l'extension.
- **Une extension peut demander une clé dans son propre formulaire**, ou écrire autour de celui de Cairn un texte trompeur, par exemple une fausse adresse à y copier. Cairn ne pré-remplit donc jamais l'adresse avec ce que dit l'extension, et son formulaire annonce qui le lit. Lis les pages d'une extension avant de l'ouvrir à tes clients.
- **Une plage privée permise montre ton réseau interne** aux clients dont le serveur s'y trouve. Donne la plus petite plage utile. Que ces adresses soient joignables ou non dépend de ton réseau : Cairn ne le règle pas et ne le vérifie pas.
- **Permettre les redémarrages d'avance, c'est laisser l'extension couper des serveurs**, dans la limite choisie. Commence par un petit nombre ; décocher la case ou révoquer l'extension l'arrête tout de suite.
- **Permettre les sauvegardes d'avance, c'est la laisser remplir les emplacements d'un serveur** et charger ses disques, dans la limite choisie. Elle ne peut ni en supprimer, ni en restaurer, ni en lire le contenu.

## Vérifier

```sh
cairn extensions info <id>          # Isolation : complète
CAIRN_TEST_SANDBOX=required go test ./internal/extension/...   # avec un compte ordinaire
```

## Les scénarios et leurs tests

| # | Scénario | Test |
|---|---|---|
| 1 | Installation valide | `TestInstallChecksSumAndSignature`, `TestPackSignInstall`, `TestExtensionCommands` |
| 2 | Manifeste invalide refusé | `TestManifestRefused` |
| 3 | Version incompatible refusée | `TestIncompatibleRefused`, `TestIncompatibleAfterCairnChanges` |
| 4 | Archive malveillante refusée | `TestHostileArchives` |
| 5 | Permission non autorisée refusée | `TestPermissionsAreEnforced`, `TestManifestRefused` |
| 6 | Activation et désactivation | `TestLifeCycle` |
| 7 | Redémarrage de Cairn | `TestReturnsAfterCairnRestarts` |
| 8 | Panne sans effet sur Cairn | `TestFailures` |
| 9 | Extension qui ne répond plus | `TestHangIsKilled`, `TestStubbornIsKilled` |
| 10 | Limites de ressources dépassées | `TestResourceLimits` |
| 11 | Jeton révoqué | `TestTokenAndRevocation` |
| 12 | Mise à jour réussie | `TestUpdateAndAutomaticRollback`, `TestExtensionFromTheConsole` |
| 13 | Mise à jour ratée, retour arrière | `TestUpdateAndAutomaticRollback`, `TestRollbackRestoresData` |
| 14 | Permissions en plus à la mise à jour | `TestApproval`, `TestExtensionFromTheConsole` |
| 15 | Désinstallation propre | `TestLifeCycle` |
| 16 | Isolation entre deux extensions | `TestStorageIsIsolated`, `TestConfinement` |
| 16 bis | Isolation entre deux clients | `TestPortalPagesAreApart`, `TestPortalForms` |
| 16 ter | Action d'un client, permise d'avance ou non | `TestCustomersAct`, `TestActionsInAdvance` |
| 16 quater | Collaborateur avec ou sans le droit de voir et d'envoyer | `TestCollaboratorForms`, `TestSharedPages`, `TestGivingPages` |
| 16 quinquies | Client prévenu, limites et refus | `TestNotify`, `TestNotifyForbidden`, `TestExtensionNotices` |
| 16 sexies | Test de connexion, ports et adresses privées | `TestProbe`, `TestProbeForbidden`, `TestCustomersProbe`, `TestPortsAndPrivateAddresses` |
| 16 septies | Lien entre deux serveurs : une extension ne nomme que ceux qu'elle voit, Cairn vérifie le propriétaire | `TestLink`, `TestCustomersLink`, `TestNetguardExtension` |
| 16 octies | Formulaire d'accès à un ancien serveur : clé jamais donnée à l'extension, collaborateur et service d'un autre refusés | `TestRequestFromAPage`, `TestTransferRequestBlock` |
| 17 | Événements | `TestEventsAndTasks`, `TestDiff`, `TestExample` |
| 18 | Secrets hors d'atteinte | `TestConfinement`, `TestConfigure` |
| 19 | Fonctions existantes intactes | la suite complète, `TestRolesOnEveryPage` |
| 20 | Environnement de démonstration | `TestExample`, `TestDemoServe` (à la main) |
| 21 | Page d'un client sans donnée d'un autre | `TestPortalPagesAreApart`, `TestExtensionPages`, `TestExtensionPagesFollowTheSpace` |
| 22 | Page d'un client en panne | `TestPortalPageFailures` |
| 23 | Adresse de webhook fausse, changée ou fermée | `TestWebhookReceived`, `TestExtensionFromTheConsole` |
| 24 | Événement vers une extension qui lit moins de choses | `TestEventsBetweenExtensions`, `TestEventAfterRightsChanged` |
| 25 | Arrêt de Cairn avec des événements en attente, sans perte ni doublon | `TestEventsSurviveCairn` |
| 26 | Événement qui fait tomber l'extension à chaque fois | `TestPoisonEvent` |
| 27 | Travail long : arrêt, coupure, limites, droits de qui regarde | `TestJobs`, `TestJobRefusals`, `TestJobsAfterCairnRestarts`, `TestExtensionJob` |
| 28 | Factures fausses, ou données sans la permission | `TestInvoiceIsChecked`, `TestInvoicesReachTheBook`, `TestInvoicesNeedPermission` |
