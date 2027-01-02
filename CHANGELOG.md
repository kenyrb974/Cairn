# Journal des versions

Ce qui change pour qui utilise Cairn. Les notes complètes de chaque version sont dans [docs/versions](docs/versions) et sur la
[page des versions](https://github.com/kenyrb974/Cairn/releases). Les numéros suivent [SemVer](https://semver.org/lang/fr/).

## v0.2.0-beta.3, 02/01/2027

Troisième version bêta. [Notes complètes](docs/versions/v0.2.0-beta.3.md). Aucune donnée à convertir.

**Ajouté**
- Console sur téléphone : menu repliable avec le compte et la déconnexion, tableaux en fiches, et installation sur l'écran d'accueil (D183, [comment](docs/CONSOLE.md#lancer-la-console)).
- Espace client : « Installation en cours » ou « Échec de l'installation » à côté du serveur, et un service sans adresse publique le dit.
- Page de statut : services réunis par groupe avec 90 jours d'historique, détail de chaque service sur demande, jours colorés selon la durée du problème, et liste des pannes mesurées, même sans incident déclaré (D182, [guide](docs/STATUS.md#services-et-pannes-mesurées)).
- Historique des actions : chaque ligne se lit en mots, avec le nom de l'automatisation, de l'extension, du client, du service ou du serveur. Nouveau filtre « Qui », aussi dans l'API (`actor`).
- Google Drive : une sauvegarde se remet sur un serveur et se vérifie, comme celles de S3 (D174). Rien à changer si le dossier est déjà partagé en lecture.
- Connecteur PufferPanel 3 : serveurs, nodes, personnes qui y ont accès et sauvegardes (`pufferpanel-backups`, D178), et redémarrage d'un serveur (D177). Une version plus ancienne ne connaît pas ces types : retire-les de `cairn.json` avant d'y revenir.
- Chiffres de Cairn pour Prometheus et Grafana, sur `/api/v1/metrics` (D176), avec un tableau de bord et des alertes prêts à importer (`deploy/prometheus`).
- Expirations : dates des domaines en `.io`, `.me`, `.sh`, `.ac` et `.us`, et un registre qui refuse de répondre est dit clairement.
- Extensions : textes des pages traduits dans des fichiers, avec `sdk.Texts` en Go et `cairn.texts` en Python ; ce qui manque se voit dans le journal (D181, [guide](docs/EXTENSION-SDK.md#les-pages)).
- Fabrication reproductible : chacun peut refaire les archives d'une version et vérifier qu'elles sont identiques à celles publiées (D180, [comment](docs/INSTALL.md#avec-le-binaire-linux-et-systemd)).
- SNMP : watts des prises Raritan, Eaton, HPE, Server Technology et Dell, et des onduleurs Eaton et Dell qui ne suivent pas la norme. NAS Synology et QNAP : disque en panne, RAID dégradé (Synology), température des disques.
- Agent : alerte quand un disque dur ne lit plus certains secteurs, même s'il se dit encore en bon état.
- Alertes sur le téléphone par ntfy, avec ton propre serveur si tu veux (D175). Une version plus ancienne ne connaît pas ce canal : retire-le de `cairn.json` avant d'y revenir.

**Plus rapide**
- Premier import des paiements : environ un tiers de temps en moins, et bien davantage quand il y a beaucoup de remboursements ([mesures](docs/CHARGE.md#limites)).

**Corrigé**
- Pterodactyl : un serveur dont le panel ne donnait pas l'allocation principale apparaissait sans adresse.
- Fiche d'un client, d'un service ou d'un serveur : elle répondait « erreur interne » quand une extension y montrait un tableau ou des onglets.
- `cairn update check`, lancé depuis une bêta, annonce la bêta suivante au lieu de répondre « Rien à faire ». `apply` n'installe toujours une bêta que si tu la nommes.
- WHMCS, livre des recettes et impayés : quand l'installation donne moins de factures par page que Cairn n'en demande, certaines étaient sautées. Le prochain import les ajoute seul. Une facture sans ligne n'arrête plus l'import.
- Cloudflare : au-delà de 100 tunnels, les suivants manquaient.
- Tickets Discord : le texte des messages que les bots écrivent avec les nouveaux composants, des sondages et des messages transférés s'affiche.
- Alertes : quand Discord, Telegram ou un autre canal demande de ralentir, Cairn attend et renvoie le message au lieu de le perdre.
- Alertes sur Discord : les noms qui contiennent `_`, `*` ou des crochets s'affichent tels quels, un lien ne peut plus être caché derrière un texte, et une console dont le nom contient « Discord » peut envoyer ses messages.
- SNMP, NAS Synology et QNAP : la place affichée est celle du volume de données le plus rempli. Sur un Synology, c'était celle de la petite partition du système : un volume plein ne donnait pas d'alerte. La courbe du disque change donc d'échelle à la mise à jour.
- Redfish : la température du processeur d'un Supermicro était parfois celle de ses régulateurs, plus chauds. La température d'un Dell et les alimentations d'un HPE sont lues aussi quand la carte n'a que les nouvelles pages de la norme. Une alimentation HPE en panne est nommée par son emplacement.
- Agent : un RAID Linux qui n'a pas pu démarrer, faute de disques, disparaissait de la page sans alerte. Il est dit hors service.
- Agent : sur une machine de plus de 60 cœurs Intel, le second processeur et les disques pouvaient manquer aux températures. La température de chaque processeur entier remplace celle de ses cœurs.
- Agent : la mémoire utilisée ne compte plus le cache de ZFS, que le système rend au besoin. Un hyperviseur sous ZFS paraissait presque plein. Le chiffre baisse donc à la mise à jour de l'agent.
- Agent : l'usure des SSD SATA et SAS est lue. Avec `smartctl` 7.3 et avant (Debian 12), seuls les SSD NVMe la donnaient, et un SSD SATA usé ne donnait pas d'alerte. Mets l'agent à jour sur la machine.
- Assistant IA : une réponse que Mistral a interrompue est dite coupée, au lieu d'être montrée comme complète.
- Proxmox VE : taille d'une sauvegarde quand le stockage n'en donne qu'une estimation.
- ClientXCMS, factures impayées : quand le client avait payé une partie avec son solde, Cairn montrait cette partie au lieu de ce qui reste à payer.
- ClientXCMS, livre des recettes : une facture payée avec le solde du client n'est plus inscrite, car le dépôt l'est déjà (D179). Les écritures déjà faites ne changent pas : [que vérifier](docs/FINANCE.md#clientxcms).
- Transfert et clone : un serveur qui a plus de deux tâches planifiées passe. Pterodactyl et Pelican n'en créent que deux par minute, et l'étape s'arrêtait là ; Cairn attend maintenant.
- Transfert depuis une archive : un `.zip` abîmé est refusé avec un message, et les fichiers à laisser de côté ne peuvent plus tout écarter (`**`).
- Alertes d'anomalie graves : la ligne est en français et donne le nom du service, du serveur ou de la machine, au lieu d'une phrase technique en anglais. Une action échouée se lit aussi en mots : « Suspendre un service », et non plus `suspend`.
- Écart D09 : son titre se lit sans connaître les champs `external_id` et `server_id`.

## v0.2.0-beta.2, 01/01/2027

Deuxième version bêta : elle corrige la première et la complète. [Notes complètes](docs/versions/v0.2.0-beta.2.md).

**À faire en mettant à jour**
- Compte MongoDB limité par `deploy/mongo-console.js` : relance ce script avant de démarrer (nouvelles collections `machine_stops` et `backup_checks`).
- Extension qui range des données par client : reconstruis-la avec ce SDK si tes références de clients contiennent un « / ». Les autres n'ont rien à faire.
- Aucune donnée à convertir. Revenir à la v0.2.0-beta.1 reste possible. Avant, retire Paymenter et FOSSBilling de `cairn.json` (elle ne démarre pas avec) et décoche les événements `stops` et `request` de tes canaux d'alerte (elle ignore le canal entier).

**Ajouté**
- Connecteurs FOSSBilling et Paymenter.
- Page État de Cairn, avec sa route d'API pour un outil de surveillance.
- Relecture entière des sauvegardes de serveurs, pour savoir si elles se lisent vraiment.
- Dernières données connues, avec leur date, quand un système est en panne.
- Arrêts et redémarrages : ce qui tombe souvent, et pourquoi.
- Dossier comptable du mois et export automatique, rentabilité par offre, serveurs internes et environnements de test, machines à vider.
- Tickets : ce que Cairn sait déjà, et un brouillon de réponse. Bilan d'incident et actions proposées par l'assistant, confirmées par une personne.
- Séparation des conteneurs d'un node (`cairn netguard`), avec les liens permis choisis dans la console.
- Espace client : service relié à un VPS Proxmox. Page de statut : disponibilité globale et chiffres clés.
- Guide de dépannage.
- Automatisations : étape « Sauvegarder le serveur », et un modèle pour refaire une sauvegarde ratée.
- Automatisations : agir quand un serveur ou une machine s'arrête souvent sans demande, dire à une extension quel serveur est concerné, et attendre la fin de son travail. Cairn propose aussi de sauvegarder un serveur qu'il a vu s'arrêter trois fois sans raison connue.
- Demandes des clients (import, sauvegarde à remettre, cession, action par une extension) : l'équipe est prévenue sur ses canaux d'alerte, et le client de la réponse. Un canal qui choisit ses événements doit cocher « Demande d'un client à traiter ».
- Extensions : `cairn extensions try` envoie aussi un formulaire (`-form`), lance un travail long (`-job`) et interroge l'API (`-api`).

**Plus rapide**
- Pages de la console sur un grand parc : jusqu'à huit fois moins d'attente selon la page ([mesures](docs/CHARGE.md)).

**Corrigé**
- `cairn suspend`, `cairn unsuspend` et `cairn finance sync` attendent la fin d'une action en cours dans la console, et refusent si le service a changé entre-temps.
- Sauvegardes de Proxmox et de Proxmox Backup Server : une sauvegarde en cours n'est plus comptée comme réussie, et un jeton sans droit est signalé au lieu de donner une liste vide. De même pour les VM de Proxmox et les domaines de Cloudflare.
- Automatisations : « Le serveur concerné » peut enfin être choisi pour un redémarrage, une suspension ou une réactivation. Le navigateur refusait d'enregistrer.
- Espace client : l'e-mail « nouvel appareil » donne l'heure de l'hébergeur, comme les pages, et non plus l'heure UTC.
- Transferts : quand Pelican refuse de restaurer une sauvegarde gardée sur un S3 à une adresse privée, Cairn dit quel réglage de Wings changer. À vérifier avant la première copie : [TRANSFERTS.md](docs/TRANSFERTS.md).
- Console en anglais : une centaine de messages d'erreur restaient en français.
- Lisibilité : les liens dans une phrase sont soulignés, et le texte secondaire de la ligne en cours est plus clair en thème sombre.
- Suspension et réactivation : la page du service attend la relecture des systèmes, quatre secondes au plus, au lieu de montrer encore l'état d'avant.
- Suspension et réactivation : un DNS ou un serveur de sauvegardes éteint ne les fait plus attendre. Une machine qui ne répond pas est abandonnée après 10 secondes au lieu de 30 (D169).
- Quand MongoDB ne répond plus, la console et l'espace client le disent en 3 secondes sur une page claire, qui se recharge toute seule. Avant, une page pouvait rester bloquée plus d'une minute (D170).
- Import par SFTP ou depuis une archive : il restait bloqué après la copie des fichiers, à l'étape des réglages, si les cases cochées au départ étaient laissées. Un import déjà bloqué se termine avec « Reprendre ce qui manque ».
- Demande d'import d'un client : quand le panel n'a pas répondu à la dernière lecture, la page le dit, au lieu d'annoncer qu'aucun serveur n'est relié.
- Automatisations : une demande de redémarrage, de suspension ou de réactivation peut de nouveau être refusée. « Refuser » affichait « page introuvable ». Une action coupée par un arrêt de Cairn est notée « à vérifier » en une minute.
- Automatisations : deux travaux de la même extension avec des réglages différents, demandés en même temps, ne sont plus confondus. Le deuxième n'était jamais fait.
- Opérations : une automatisation ou une extension qui a demandé une opération est montrée par son nom.
- Assistant : un petit modèle local n'oublie plus le brouillon de réponse ni le bilan, et un champ mal écrit ne fait plus perdre toute la réponse.
- Suite à une relecture de tout le code : comptabilité et suspensions, connecteurs, alertes et tâches, espace client, transferts, demandes à approuver, assistant, extensions et sessions des clients.
  Détails : décisions D162 à D166 de [DESIGN.md](docs/DESIGN.md).
- E-mails : lisibles par tous les serveurs (nom d'expéditeur avec accents, longues lignes, `Message-ID`), et connexion aux serveurs qui n'acceptent que `LOGIN`.
- Exemple HAProxy de la [haute disponibilité](docs/HAUTE-DISPONIBILITE.md) : il ne transmettait pas l'adresse du visiteur. Si tu l'as copié, ajoute `option forwardfor`.

## v0.2.0-beta.1, 28/12/2026

Version bêta : transferts de serveurs, espace client qui agit, supervision du matériel, automatisations, mise à jour assistée. [Notes complètes](docs/versions/v0.2.0-beta.1.md).

## v0.1.0, 26/12/2026

Première version publiée. [Page de la version](https://github.com/kenyrb974/Cairn/releases/tag/v0.1.0).
