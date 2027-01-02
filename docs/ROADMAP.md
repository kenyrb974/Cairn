# Roadmap de Cairn

États : À faire, En cours, Implémenté (codé), Testé (tests automatiques verts), Validé (accepté par le mainteneur), Bloqué.
Chaque lot attend que les fondations du précédent soient vérifiées.

| Ordre | Lot | Contenu | Condition de sortie | État |
| --- | --- | --- | --- | --- |
| 1 | A. Audit | État des lieux du code, des tests et de la sécurité | Relu | Implémenté |
| 2 | B1. Défauts du noyau | Arrêt propre, isolation des pannes, console sans compte, redirections, import et livre, grands inventaires, alertes | Un test par défaut, tous verts | Testé |
| 3 | B2. Fondations | Actions interrompues, version de schéma, `/readyz`, CI (accès concurrents, MongoDB, analyse, vulnérabilités, Windows) | Une base existante se met à jour sans perte | Testé |
| 4 | Fonctions réunies avec le noyau | Statut public, style Granit, recherche, capacité, pannes, rôles, comptabilité, changements, Cloudflare, banque | Tous les tests passent ensemble | Testé |
| 4 bis | Configuration dans la console | Systèmes, tâches, alertes, finances, reprise des fichiers, démarrage sans `cairn.json` | Un Cairn vide se configure sans fichier | Testé |
| 4 ter | Saisie à la main | Clients, services, VPS et machines ajoutés depuis les pages, boutons « Ajouter », dossiers de sauvegardes autorisés | Un hébergeur sans outil branché tient son parc dans Cairn | Testé |
| 5 | C. Base des extensions | Processus séparés, contrat versionné, manifeste strict, identité, permissions, stockage isolé | Une extension en panne n'affecte pas Cairn | Testé |
| 6 | D. SDK et événements | SDK Go, bus d'événements, API, commandes, section web | Contrats documentés et versionnés | Testé |
| 7 | E. Validation | `cairn-extension-example` et ses scénarios de test | Tous les scénarios passent | Testé |
| 7 bis | Espace client | Isolation par client, espace client et API client dans un processus à part, connexion OpenID Connect ou depuis le site de l'hébergeur, lien vers le panel, sessions gardées au redémarrage, double authentification, e-mails ([PORTAL.md](PORTAL.md)) | Aucun accès croisé entre deux clients | Testé |
| 7 ter | Expirations | Alertes avant la fin des domaines (RDAP) et des certificats, page, réglages, dates saisies | Aucune date devinée, réseau local non contacté | Testé |
| 7 quater | Tickets de support | Tickets ClientXCMS et Discord en lecture, reliés aux clients ([TICKETS.md](TICKETS.md)) | Aucun ticket enregistré ni montré hors de la permission `tickets` | Testé |
| 7 quater bis | Tickets et diagnostic | Incidents, mesures, actions et procédures autour d'un ticket, brouillon de réponse par l'IA relu par une personne ([TICKETS.md](TICKETS.md#ce-que-cairn-sait-déjà)) | Rien d'affiché hors des droits du compte, rien d'envoyé sans confirmation | Testé (fournisseur d'IA simulé) |
| 7 quater ter | Arrêts qui reviennent | Serveurs et VM qui s'arrêtent sans demande, points communs, alerte, API ([PERFORMANCES.md](PERFORMANCES.md#arrêts-et-redémarrages)) | Un silence du système n'est jamais pris pour un plantage | Testé, essayé avec un vrai Pterodactyl jetable |
| 7 quinquies | Distribution personnalisée | Nom, couleur et logo dans la console, dossier de distribution, extensions livrées, image Docker ([DISTRIBUTION.md](DISTRIBUTION.md)) | Un hébergeur a sa version sans modifier le code | Testé |
| 7 sexies | Automatisations | Règles « quand, à condition que, alors préviens-moi », essai sans effet, historique ([AUTOMATIONS.md](AUTOMATIONS.md)). Étapes avec accord, « sinon » et limites contre les boucles | Une règle prévient une fois, au bon moment, et ne répète jamais une action | Testé |
| 7 septies | Espace client personnalisé | Quatre thèmes et ceux qu'on ajoute (fichier, distribution, extension), clair ou sombre au choix du client, pages ajoutées par des extensions ([PORTAL.md](PORTAL.md)) | Aucune donnée d'un client dans la page d'un autre | Testé |
| 7 octies | Croissance | Relevé mensuel des clients et services, arrivées, départs, ancienneté, revenu récurrent d'après le livre | Aucun chiffre avant le premier relevé | Testé |
| 7 nonies | Adresses IP | Plages, réservations, conflits, prochaine adresse libre | Une adresse n'est jamais réservée deux fois | Testé |
| 7 decies | Recherche dans les logs | Lecture de Loki, masquage, permission à part, historique des recherches ([LOGS.md](LOGS.md)) | Un technicien trouve une erreur sans se connecter à la machine | Testé |
| 7 undecies | Centre d'incidents et SLA | Pannes non déclarées, chronologie, clients touchés, bilan ; engagements, exclusions, rapports ([STATUS.md](STATUS.md), [SLA.md](SLA.md)) | Le temps non mesuré n'est jamais compté comme disponible | Testé |
| 7 undecies bis | Bilan d'incident proposé par l'IA | Brouillon du bilan, suites à cocher et résumé pour les clients, à partir de la chronologie ; arrêts sans demande dans la chronologie ([STATUS.md](STATUS.md#centre-dincidents)) | Rien d'envoyé sans relecture, rien d'enregistré sans une personne, texte de l'équipe jamais remplacé | Testé (fournisseur d'IA simulé) |
| 7 undecies ter | Automatisations proposées | Propositions à partir des redémarrages à la main, des arrêts et de la dernière lecture ([AUTOMATIONS.md](AUTOMATIONS.md)) | Rien créé sans une personne, faits montrés selon les droits | Testé |
| 7 undecies quater | Réglages sans effet | « À corriger » dans Configuration : clé refusée, clé client absente, alertes muettes, comptes sans double authentification (D150) | Lecture seule, selon les droits | Testé |
| 7 undecies quinquies | Actions proposées par l'IA | Choix dans une liste préparée par Cairn selon les droits, puis page de confirmation habituelle (D151) | Rien de lancé par la réponse, clé inconnue ignorée, jamais de suspension | Testé (fournisseur d'IA simulé) |
| 7 duodecies | Trésorerie et contrôles de facturation | Solde attendu mois par mois, version prudente, incohérences entre services, factures et paiements ([FINANCE.md](FINANCE.md)) | Aucune somme inventée : ce qui n'est pas connu est annoncé | Testé |
| 7 terdecies | Résiliations et simulation des prix | Quand, comment et dans quelles offres les services s'arrêtent ; essai d'un prix ou d'une promotion sur une offre ([FINANCE.md](FINANCE.md)) | Rien d'enregistré, réaction des clients jamais devinée | Testé |
| 7 quaterdecies | Rentabilité par machine et besoins en matériel | Revenu, coût et clients à ajouter par machine ([FINANCE.md](FINANCE.md)) ; date où la place manque et machines à commander ([PERFORMANCES.md](PERFORMANCES.md)) | Rythme mesuré, jamais supposé | Testé |
| 7 quaterdecies quinquies | Environnements de test et serveurs internes | Marqués à la création d'un clone ou sur la fiche, avec une date de fin et une nouvelle copie depuis l'original ([TRANSFERTS.md](TRANSFERTS.md#environnement-de-test)) | Une date passée est signalée | Testé |
| 7 quaterdecies quater | Rentabilité par offre, catégorie et service | Part de machine selon la taille, place non vendue à part ([FINANCE.md](FINANCE.md#par-offre-catégorie-et-service)) | Une part inconnue est annoncée | Testé |
| 7 quaterdecies ter | Machines à vider | Machines peu utilisées sur 30 jours, et plan pour déplacer les serveurs d'un node ([PERFORMANCES.md](PERFORMANCES.md#machines-à-vider)) | Rien ne bouge sans une copie confirmée | Testé |
| 7 quaterdecies bis | Dossier du mois | Rapport lisible sans Cairn et tableaux CSV, contenu au choix, tâche mensuelle et API ([FINANCE.md](FINANCE.md)) | Un compte ou un jeton n'y trouve rien qu'il ne peut déjà lire | Testé |
| 7 quindecies | Factures et paiements d'une extension | Livre, impayés, prévisions et contrôles, comme ClientXCMS et WHMCS ([EXTENSION-SDK.md](EXTENSION-SDK.md#donner-les-factures-et-les-paiements)) | Une seule facture fausse, et rien n'est inscrit | Testé (facturation simulée) |
| 8 | B3. Sauvegarde de Cairn | Archive chiffrée (base, clés, fichiers, extensions), page de la console, tâche de nuit, restauration en ligne de commande ([RESTORE.md](RESTORE.md)) | Une restauration complète testée | Testé |
| 8 bis | Assistant IA | Explication d'une panne ou d'un journal, en lecture seule, texte masqué et relu avant l'envoi ([ASSISTANT.md](ASSISTANT.md)) | Rien ne part sans confirmation ; essai sur un vrai modèle | Testé avec un petit modèle local (Ollama), pas avec un service en ligne |
| 9 | F1. Supervision | Métriques Prometheus, iLO, IPMI et SNMP, consommation, historique, seuils ([PERFORMANCES.md](PERFORMANCES.md)) | Une machine suivie par Prometheus apparaît dans Performances | Testé |
| 10 | F2. Adaptateurs | Autres panels, facturations, IPAM, sur de vraies réponses de test | Paymenter : clients, services, suspension et tickets, essayés sur un vrai Paymenter 1.6.3. FOSSBilling : les mêmes et la comptabilité, essayés sur un vrai FOSSBilling 0.8.9. PufferPanel : serveurs, nodes, sauvegardes et redémarrage, essayés sur un vrai PufferPanel 3.0.9. Reste : autres panels, IPAM | En cours |
| 11 | F3. Continuité | RPO, RTO, tests de restauration | Pour Cairn lui-même (D114). Pour les serveurs des clients : âge maximal, et lecture complète de la dernière sauvegarde (D160), essayée sur un vrai Pterodactyl jetable ; aucun essai de démarrage | Testé |
| 11 bis | F3. Haute disponibilité | Deux Cairn sur une base : relais, sessions partagées, réglages suivis | L'actif et la base principale tués : personne n'est déconnecté, relais en 2 minutes | Testé |
| 11 ter | F3. Isolation de la base | Compte MongoDB qui ne change ni l'historique ni le livre, contrôle des droits au démarrage ([MONGODB.md](MONGODB.md)) | MongoDB refuse la modification ; sauvegarde, essai et restauration marchent | Testé |
| 11 quater | F3. Mise à jour assistée | Sauvegarde, remplacement, vérification et retour arrière avec systemd ([MISE-A-JOUR.md](MISE-A-JOUR.md)) | Une version en panne est remplacée seule par l'ancienne, base transformée comprise | Testé |
| 11 quinquies | F3. État de Cairn | Page et API : base, lectures, tâches, alertes, sauvegarde, disque, extensions ([INSTALL.md](INSTALL.md)) ; niveau d'essai de chaque connecteur ([CONNECTEURS.md](CONNECTEURS.md)) | Une alerte qui ne part plus se voit ailleurs que dans le journal | Testé |
| 11 sexies | F3. Système en panne | Dernières données connues gardées et datées, réponses vides ou inattendues mises en doute, MongoDB coupé ou bloqué puis revenu ([CONNECTEURS.md](CONNECTEURS.md#quand-un-système-va-mal)) | Rien ne disparaît de la console, rien n'est décidé sur une donnée ancienne | Testé, essayé avec un vrai Pterodactyl et un vrai FOSSBilling jetables derrière un relais qui simule les pannes |

SBOM, signature et licences des dépendances : publiés avec la v0.1.0. La vérification par `gh attestation verify` a été essayée sur les archives et l'image de la v0.2.0-beta.2.

## Priorités

Un niveau commence quand ce dont il dépend est fini. Rien ici n'est promis pour une date.

| Niveau | Travail | Dépend de |
| --- | --- | --- |
| **P0. Base stable** | Essai réel de chaque connecteur sur un système de test : WHMCS, Proxmox, Cloudflare, Google Drive. Fait : Pterodactyl, Pelican, Paymenter, FOSSBilling, Proxmox Backup Server, et S3 sur un serveur Garage | Un accès de test par système |
| P0 | Alertes, assistant IA, tickets Discord et pages d'extension de l'espace client essayés en vrai | Une clé ou un jeton de test |
| P0 | Première version officielle, avec SBOM et binaires signés | Les lignes au-dessus |
| **P1. Supervision** | Mesures de Proxmox VE et des serveurs de Pterodactyl et Pelican : fait, à essayer sur un vrai Proxmox | Un accès de test |
| P1 | Agent léger et facultatif, pour ce qu'aucune API ne donne ([AGENT.md](AGENT.md)) : fait pour Linux, essayé avec systemd ; températures et ZFS testés seulement avec de fausses valeurs. Pools ZFS, RAID Linux et santé SMART hors Proxmox : fait, avec de fausses valeurs. Seuils par machine et prévision du processeur et de la mémoire : fait ([PERFORMANCES.md](PERFORMANCES.md)). Surveillance HTTP, TCP et DNS chaque minute : fait ([STATUS.md](STATUS.md#adresses-surveillées)). Windows : fait, essayé sur Windows Server. Consommation électrique, iLO, IPMI et SNMP : fait, sans vraie carte ni onduleur | Une machine physique de test |
| P1 | Séparer les conteneurs d'un node ([NETGUARD.md](NETGUARD.md)) : fait, avec un plan écrit à la main ou choisi dans la console, essayé avec de vrais conteneurs et sur un vrai node Wings, blocage compris. Reste un essai de longue durée, avec un vrai jeu et un redémarrage | Un node de test |
| P1 | Espace client : lien vers le panel, sessions gardées au redémarrage, double authentification et e-mails : fait, essayé avec un serveur d'envoi jetable, avec et sans TLS. Reste la réception dans de vraies boîtes | Un compte d'envoi |
| P1 | Déconnexion demandée par le fournisseur d'identité (OpenID Connect), équipe et clients : fait et essayé sur un vrai Keycloak | |
| **P2. Extensions et distributions** | Actions proposées par une extension et approuvées par une personne : fait pour suspendre, réactiver, redémarrer et sauvegarder | |
| P2 | Plusieurs pages, formulaires, webhooks entrants, événements entre extensions, traductions du manifeste et des pages (fichiers, D181), et droits donnés par rôle dans une extension : fait | |
| P2 | Dépendances facultatives, extensions incompatibles, effacement d'un secret d'extension : fait, tests automatiques | |
| P2 | Créer une extension en Go ou en Python avec une commande, et l'essayer sans installer Cairn : fait, essayé sous Linux avec les deux langages | |
| P2 | Canaux stable, bêta et développement pour les mises à jour d'une extension : fait, tests automatiques avec un faux GitHub | |
| P2 | Commandes `cairn` apportées par une extension : fait, essayé avec l'extension d'exemple | |
| P2 | Plusieurs pages par extension dans l'espace client, avec onglets et liens : fait, essayé avec des données fictives | |
| P2 | Extensions et clients : prévenir un client, page ouverte à un collaborateur, liens vers l'espace client, bloc de code, test de connexion, ports et adresses privées, plusieurs extensions dans un dépôt GitHub (D135) : fait, tests automatiques seulement | Un vrai téléphone, un vrai dépôt |
| P2 | Extension comme source de données : fait pour les serveurs, les machines, les sauvegardes et les domaines, essayé avec un faux système | Un vrai système à relier |
| P2 | Distribution : pages visibles et raccourcis du menu : fait. Connexion externe : elle se règle sur chaque installation, car elle a besoin d'un secret | |
| P2 | Tâches longues : file, progression, reprise, annulation, historique : fait, utilisé par l'import des paiements et les sauvegardes de Cairn lancées à la main | |
| P2 | Budget de jetons et journal de consommation de l'assistant IA : fait, jetons comptés avec un modèle local, à essayer avec un fournisseur en ligne | Une clé de test |
| P2 | Redémarrage par le client et API client qui agit, avec un droit à part : fait, page essayée sur un vrai Pterodactyl jetable, y compris avec un serveur qui retombe | |
| P2 | Processeur, mémoire, disque et réseau de ses serveurs montrés au client, page et API : fait, page essayée sur un vrai Pterodactyl jetable | |
| P2 | Sauvegardes en libre-service : création, téléchargement et restauration par le client, avec trois droits à part ([PORTAL.md](PORTAL.md#sauvegardes-en-libre-service)) : fait, essayé sur un vrai Pterodactyl et un vrai Pelican jetables. Sauvegardes du panel gardées sur S3 : essayé avec Pelican et Garage, espace client et transferts | |
| **P3. Transferts et automatisation** | Transfert des fichiers entre deux serveurs Pterodactyl : fait et essayé sur un vrai panel jetable ([TRANSFERTS.md](TRANSFERTS.md)). Serveur de 21 Go, node tué en pleine copie compris (D127) : essayé sur un panel jetable ; pas entre deux machines reliées par Internet. Variables de démarrage, tâches planifiées, temps restant et lien avec le service (D78) : fait, essayé sur le même panel sauf le temps restant. Fichiers laissés de côté, vitesse limitée, départ plus tard, contrôle de la place sur la machine de Cairn et bilan gardé (D82) : fait, essayé sur le même panel. Import depuis un autre hébergeur (panel ou archive) : fait. Par SFTP, avec l'empreinte à comparer (D85) : fait, essayé avec le SFTP de Wings, pas chez un autre hébergeur. Clé SSH, et import par SFTP demandé par un client : fait, essayé avec le SFTP de Wings et un vrai Pelican jetable, empreinte fausse, reprise et retour en arrière compris. Bases MySQL et MariaDB, quand Cairn peut joindre leur serveur (D83) : fait, essayé sur le même panel, de MariaDB 11 et MySQL 8 vers MariaDB 11, coupure et reprise comprises. Deux copies à la fois sur ce panel, tuées net puis reprises : essayé. Celles d'un autre hébergeur, si elles sont ouvertes depuis Internet (D115) : fait, essayé entre deux conteneurs MariaDB 11 et MySQL 8, pas chez un vrai hébergeur. Base PostgreSQL vers une base vide donnée par une personne (D116) : fait, essayé entre deux bases PostgreSQL 17 ; tables à partitions non prises en charge. Cloner un serveur dans un nouveau que le panel crée (D84) : fait, essayé sur le même panel et sur Pelican. Domaines d'un serveur transféré changés chez Cloudflare après validation (D87) : fait, essayé avec un faux Cloudflare seulement. Chez OVHcloud et sur PowerDNS aussi (D126) : fait, essayé sur un vrai PowerDNS 4.9 ; OVHcloud avec des tests automatiques seulement. Import demandé par un client depuis son espace : fait. Export d'un serveur en archive : fait, avec reprise du téléchargement et date de suppression (D86), essayé sur le même panel. Bases de données dans l'archive, et export lancé par le client (D125) : fait, bases essayées avec MariaDB 11, MySQL 8 et le programme `mysql` ; écriture dans le serveur, archive et retrait du dossier essayés sur un vrai panel jetable | |
| P3 | Procédures d'intervention, étape par étape, reliées aux anomalies, avec l'historique de chaque suivi ([PROCEDURES.md](PROCEDURES.md)) : fait | Aucune |
| P3 | Automatisations dessinées en blocs, qui peuvent ouvrir une procédure ([AUTOMATIONS.md](AUTOMATIONS.md)) : fait. Plusieurs conditions, copie et modèles : fait. Suites d'étapes qui agissent, avec l'accord d'une personne ou permises d'avance (D110) : fait, redémarrage essayé sur un vrai Pelican jetable ; suspension par une suite, avec l'accord d'une personne, essayée sur de vrais Paymenter et Pelican jetables | Aucune |
| P3 | Catalogues d'extensions, avec la clé attendue de chacune ([EXTENSIONS.md](EXTENSIONS.md#catalogues)) : fait, aucun catalogue public n'existe encore. Dépôts GitHub privés, avec un jeton : fait, jamais essayé avec un vrai dépôt privé | Aucune |
| P3 | Cession d'un service à un autre client, avec l'accord des deux ([PORTAL.md](PORTAL.md#céder-un-service)) : fait. L'équipe change elle-même le titulaire dans la facturation et le panel | Aucune |
| P3 | Déploiement de services : la facturation continue de créer les serveurs, Cairn signale un service payé sans serveur | Aucune |

## Ce que les extensions demandent au noyau

- Fait : arrêt propre, pannes isolées, tâches de fond attendues, actions suivies jusqu'à leur résultat, version de schéma.
- Fait : table unique des permissions (rôles), chiffrement des secrets enregistrés (Cloudflare).
- Fait : événements des extensions gardés dans la base, repris après un arrêt, mis de côté après quatre échecs et renvoyés à la demande.
- Fait : opérations longues en parallèle, avec limites, priorités et réservation des serveurs. Deux copies simultanées : essayé sur de vrais panels jetables, Pterodactyl et Pelican.
- Fait : travaux longs lancés par une extension, avec avancement, arrêt et reprise. Tests automatiques et démonstration ; aucune extension réelle ne s'en sert encore.
- Fait : lire l'avancement des transferts et les demandes des clients (`transfers:read`, D137). Tests automatiques seulement.
- Fait : placer dans une page de l'espace client le formulaire de Cairn où un client donne l'accès à son ancien serveur (`portal:requests`, D143). Tests automatiques seulement.
- Fait : composants de pages (graphiques, tableaux triables avec recherche, onglets, avancement, confirmation). Formulaires d'extensions dans l'espace client, avec un stockage par client (essayés avec des données fictives). Actions permises d'avance avec un nombre par heure, et redémarrage demandé par un client pour son serveur (essayés avec des données fictives).
- Fait : onglets, et blocs d'une extension sur le tableau de bord, les fiches (serveur, service, client) et l'accueil de l'espace client (D96). Pages essayées avec une extension de démonstration.
- Fait : fournisseurs de connexion des clients décrits par une extension, OAuth 2 compris (D98). Échange OAuth 2 essayé avec un vrai Gitea ; pages essayées avec un faux fournisseur seulement.
- Fait : page Sécurité des clients, sessions, dernières connexions et alerte pour un nouvel appareil (D99). Page essayée avec deux navigateurs ; e-mail reçu par Mailpit, pas par une vraie boîte.
- Fait : alertes de consommation choisies par les clients, et courbes sur 30 jours et un an (D100). Alerte de disque essayée sur un vrai Pterodactyl jetable ; processeur, mémoire et e-mail, par les tests automatiques ; courbes longues, avec des mesures fabriquées.
- Fait : textes des e-mails aux clients modifiables dans la console ou par une distribution, en français et en anglais (D101).
- Fait : historique des opérations des clients, page et API (D102). Relancer `deploy/mongo-portal.js` avant de l'activer.
- Fait : droits et date de fin d'un collaborateur modifiables sans nouvelle invitation, et invitations que l'hébergeur peut fermer.
- Fait : incidents et maintenances qui touchent les services d'un client, page, bandeau, e-mail et API (D103).
- Fait : tickets ClientXCMS listés au titulaire, avec un lien pour répondre (D104). Relancer `deploy/mongo-portal.js` avant de l'activer. Essayé avec un faux ClientXCMS seulement.
- Fait : connexion externe des clients qui suit le fournisseur : nom et adresse, groupe demandé, nouvelle vérification après quelques heures (D105). Essayé sur un vrai Keycloak ; Microsoft et Google : jamais essayés.
- Fait : sauvegarde gardée sur S3, sur Google Drive ou dans un dossier, remise sur un serveur par l'équipe ou à la demande d'un client (D106). Essayé avec un stockage Garage, un dossier et un vrai Pterodactyl jetable. Google Drive : essayé avec un faux service seulement (D174). Archives chiffrées : pas prises en charge.
- Fait : espace client installable sur iPhone et Android, avec notifications (D109). Chiffrement vérifié avec l'exemple de la RFC 8291, pages et affichage d'une notification essayés dans Chromium avec un faux service d'envoi ; jamais essayé sur un vrai téléphone, ni avec les services d'Apple, Google, Mozilla et Microsoft.
- Fait : l'application installée se rouvre avec Face ID, l'empreinte ou le code du téléphone (D124). Essayé dans Chromium avec un téléphone simulé et une vraie vérification WebAuthn ; jamais essayé sur un vrai téléphone.
- Fait : joueurs connectés, comptés par Cairn sur les serveurs de jeux et montrés au client si l'hébergeur le veut (D107). Essayé avec un vrai Counter-Strike 1.6, Minestom (Minecraft Java) et Dragonfly (Bedrock, deux joueurs connectés). Réponse d'un vrai FXServer (FiveM) lue pendant son démarrage, faute de clé de licence. Autres jeux Steam : tests automatiques seulement.
- Fait : VPS Proxmox dans l'espace client, reliés à la main : état, mesures, dates des sauvegardes et redémarrage (D145). Essayé avec un faux Proxmox seulement.
- Fait : conditions pour céder un service, et vérifications montrées à l'équipe avant de l'appliquer.
- Fait avec les lots C et D : jetons révocables par extension, stockage isolé, événements (identifiant, date, source, version), contrat v1.

## Extensions : prévu plus tard

- Bases de données et réglages dans la copie d'un serveur d'extension, fournisseurs d'identité.
- Connecteur apporté par une extension (serveurs, machines, domaines, sauvegardes, mesures, redémarrage, clients, services, factures et paiements, suspension, changement DNS) : fait. Suspension essayée sur un vrai Pterodactyl avec une facturation inventée ; factures et paiements testés seulement avec une facturation simulée ; changement DNS testé seulement avec un DNS simulé. Copie d'un serveur vers un vrai Pterodactyl et l'inverse : essayée avec une extension d'essai. Mesures et redémarrage essayés sur un vrai Docker ; sauvegardes testées seulement avec un système simulé.
- Actions directes sur les systèmes que Cairn connaît déjà : aucune permission ne le permet, une extension passe par une demande.
- Essai sur un vrai poste Windows : seuls les tests automatiques y ont tourné.

## Limites connues du noyau

- Grands parcs : 10 000 services inventés essayés dans la console ([CHARGE.md](CHARGE.md)). Jamais essayé avec un vrai parc de cette taille.
- Mise à niveau depuis la v0.1.0 et retour arrière : essayés avec le programme publié et des données fictives, console, espace client et sauvegarde. Coupures brutales (`kill -9`) essayées pendant une restauration, une sauvegarde et des saisies comptables. Pas essayé : une vraie coupure de courant.
- Isolation entre clients : un test essaie toutes les adresses à identifiant de l'espace client et de son API depuis un autre client et depuis un collaborateur limité. Il ne couvre pas un piratage du programme lui-même, dont le compte MongoDB lit les documents de tous les clients (D68).
- Le compte MongoDB réduit de l'espace client peut lire les documents de tous les clients (`portal_index`, sans donnée interne), même si une page n'en charge qu'un : MongoDB n'a pas de droit par document.
- Les secrets de double authentification des comptes sont chiffrés avec `cairn.key` : sans cette clé, seuls les codes de secours ou `cairn user 2fa-off` rouvrent un compte.
- L'import WHMCS relit la liste des factures payées à chaque passage, et le détail des seules nouvelles ; une suspension relit toutes les sources.
- Les réponses de test sont écrites à la main, et peuvent différer d'un vrai système. Ce qui a été essayé pour de vrai est dans [CONNECTEURS.md](CONNECTEURS.md). Pour l'essentiel, seuls Pterodactyl, Pelican, ClientXCMS, Paymenter, FOSSBilling, S3 (Garage), OpenID Connect (Keycloak, Authelia, Dex, Gitea) et l'envoi d'e-mails (Mailpit) ont été essayés.
- Expirations : lecture essayée le 2 janvier 2027 sur de vrais registres, pour une vingtaine d'extensions dont `.fr`, `.com`, `.net`, `.org`, `.uk`, `.io` et `.dev`. Le registre de `.xyz` refuse de répondre à certains hébergeurs, celui de `.br` après quelques questions ; pas de date automatique pour les extensions dont le registre ne la publie pas (`.de`, `.nl`, `.ch`, `.eu`…) ; Cairn doit joindre Internet sans proxy.
