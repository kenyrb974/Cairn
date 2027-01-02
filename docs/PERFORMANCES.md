# Performances des machines

La page **Technique > Performances** montre le processeur, la mémoire, le disque et le réseau de tes hôtes, VM, conteneurs, stockages
et serveurs de panel : maintenant, puis sur 24 heures, 7 jours, 30 jours ou un an.

## Mise en route

Rien à installer ni à régler. Branche Proxmox VE dans **Réglages > Configuration** avec un jeton en lecture seule (rôle `PVEAuditor` sur `/`),
puis laisse tourner `cairn web`. Pour les serveurs de Pterodactyl et Pelican, ajoute à leur source la **clé client** d'un compte
administrateur (`ptlc_…` ou `pacc_…`), la même que pour les redémarrer. Il mesure toutes les 5 minutes ; les premiers chiffres arrivent quelques minutes après.

Pour les températures, tous les disques, ou une machine sans Proxmox VE, installe l'agent, facultatif : [AGENT.md](AGENT.md).

### Tu as déjà Prometheus

**Réglages > Configuration > Systèmes**, groupe « Mesures » : donne l'adresse de ton Prometheus. Cairn y lit, toutes les 5 minutes, ce que `node_exporter`
(Linux) et `windows_exporter` disent de chaque machine : processeur, mémoire, disques, réseau et, sous Linux, températures. Pas besoin de l'agent en plus.

- Une machine déjà dans Cairn est reconnue par son nom ou son adresse, quand une seule correspond : ses mesures complètent alors les siennes, et celles de Proxmox
  ou du panel passent avant. Les autres apparaissent sous le nom que leur donne Prometheus, dans Performances seulement.
- Seuils, prévisions, alertes et automatisations s'y appliquent. Tes règles d'alerte de Prometheus restent chez lui.
- Le débit attend que Prometheus suive la machine depuis 5 minutes : avant, il serait trop bas.
- Interfaces comptées : les vraies. Ponts, tunnels, VLAN et interfaces de VM ou de conteneurs répètent le même trafic. Les systèmes de fichiers en réseau sont laissés de côté.
- Prometheus n'a pas de mot de passe à lui : sur une autre machine, mets-le derrière un proxy en HTTPS. Dans `cairn.json` : `{"name": "mesures", "type": "prometheus", "url": "http://127.0.0.1:9090"}`,
  avec `identifier_env`, `token_env` et `tenant` si besoin.

### Watts, pannes matérielles, onduleurs et switchs

Trois types de système du même groupe « Mesures » lisent le matériel lui-même. Chacun prend une **liste d'appareils** (60 au plus) qui partagent un compte.

| Type | Pour | Compte à créer |
| --- | --- | --- |
| **iLO, iDRAC et Redfish** | Les serveurs physiques avec une carte de gestion qui parle Redfish : iLO 4 ou plus, iDRAC, XClarity, Supermicro récents. Watts, température du processeur, pannes d'alimentation, de ventilateur, de mémoire | Lecture seule (sur iLO : le seul droit « Login ») |
| **IPMI** | Les cartes trop anciennes pour Redfish. Watts et température si la carte connaît DCMI, pannes d'alimentation, de ventilateur et de disque | Niveau « User ». Certaines cartes, dont des Supermicro, refusent les watts à ce niveau : Cairn le dit au test |
| **SNMP** | Onduleurs (norme UPS-MIB, APC, Eaton, Dell), prises mesurées (APC, Raritan, Eaton, HPE, Server Technology, Dell), switchs, NAS, Linux avec `snmpd`. Watts, passage sur batterie, trafic, processeur, mémoire, disque. Synology et QNAP : volume le plus rempli, disque en panne et température ; RAID dégradé sur Synology | v3 signée et chiffrée (SHA et AES), ou une communauté v2c en lecture seule |

Une ligne par appareil : son adresse, puis si besoin le nom de la machine dans Cairn.

```
192.168.1.50 pve1
192.168.1.51:8443 pve2 sha256:3f1c…
```

- Avec un nom, les mesures rejoignent celles que la machine a déjà : les watts d'une carte iLO s'affichent sur la page de l'hôte Proxmox. Sans nom, Cairn essaie avec celui que donne l'appareil, sinon il lui fait une ligne à part.
- **Certificat.** Ces cartes fabriquent le leur, que rien ne garantit. Le test affiche alors son empreinte : vérifie que c'est la bonne, puis ajoute-la au bout de la ligne. Si le certificat change, Cairn n'envoie plus le mot de passe et le signale. Une autorité à toi se colle dans « Certificat ».
- **Réseau.** Garde ces cartes sur un réseau séparé. IPMI laisse n'importe qui sur ce réseau récupérer de quoi deviner un mot de passe faible, et SNMP v2c circule en clair.
- La **consommation** d'une période, en kWh, n'additionne que les heures mesurées. Celle d'un onduleur ou d'une prise est celle de ce qui est branché dessus : elle n'est pas ajoutée au total des hôtes.
- Une panne matérielle passe en haut de Performances et part sur tes canaux d'alerte (« Machine saturée ou disque bientôt plein »). Elle finit quand l'appareil la dit réparée, pas quand il se tait. L'automatisation « Une machine consomme trop d'électricité » réagit aux watts.
- Une carte de gestion répond même quand le système de la machine est arrêté : pour savoir si elle tourne, garde Proxmox ou l'agent.
- Dans `cairn.json` : `{"name": "baie", "type": "redfish", "hosts": ["192.168.1.50 pve1"], "identifier_env": "CAIRN_ILO_USER", "token_env": "CAIRN_ILO_PASSWORD"}`. Pour `snmp` v2c, `token_env` seul contient la communauté ;
  en v3, `identifier_env` est l'utilisateur, `token_env` le mot de passe d'authentification et `client_token_env` celui de chiffrement.

Essayé sur des serveurs simulés : un vrai `snmpd` en v2c et v3, les réponses enregistrées de vrais onduleurs, prises et NAS (collection publique de LibreNMS, les watts correspondent aux siens), le simulateur `ipmi_sim`, et pour Redfish le serveur de référence du DMTF, avec son exemple, et les relevés publics de sept vrais serveurs (Dell R740 et R7525, HPE DL380 et DL385 Gen10, Lenovo SR630 V2, deux Supermicro). **Pas encore sur une vraie carte iLO, iDRAC, un onduleur ou une prise.**

## Ce qui est mesuré

| | Processeur | Mémoire | Disque | Réseau |
| --- | --- | --- | --- | --- |
| Hôte | Oui | Oui | Celui du système | Oui, si Proxmox donne son historique |
| VM | Oui | Oui, telle que Proxmox la voit | Non : Proxmox ne voit pas l'intérieur | Oui |
| Conteneur | Oui | Oui | Oui | Oui |
| Stockage | | | Oui | |
| Serveur de panel | Oui, par rapport à sa limite | Oui | Oui | Oui |

- Une VM ou un hôte arrêté n'est pas mesuré : sa courbe s'arrête, elle ne tombe pas à zéro.
- Le débit d'une VM se calcule entre deux mesures. Il manque donc à la première, et après un redémarrage.
- Un stockage partagé n'apparaît qu'une fois.
- Un serveur de panel sans limite de processeur, de mémoire ou de disque n'a pas de pourcentage pour cette ligne. Éteint, seul son disque est mesuré.
  Suspendu ou en cours d'installation, il ne l'est pas.
- Un panel ne donne ses mesures qu'un serveur à la fois, et refuse par défaut plus de 256 demandes par minute pour un compte. Cairn en envoie
  au plus 100 par minute, et mesure 180 serveurs à chaque passage. Au-delà, il les prend à tour de rôle : jusqu'à 360 serveurs, chacun est mesuré
  toutes les 10 minutes ; avec plus, des courbes auront des trous. Un node qui ne répond pas est laissé de côté jusqu'au passage suivant.

## Joueurs connectés

Désactivé au départ : coche « Compter les joueurs des serveurs de jeux » en bas de la page Performances. Une seconde case montre ce nombre aux
clients, pour leurs propres serveurs.

- Toutes les 5 minutes, Cairn pose aux serveurs de tes panels la question d'une liste de serveurs publique. Rien à installer, aucun compte.
- Reconnus : Minecraft Java (1.7 et plus) et Bedrock, FiveM, RedM, et les jeux Steam qui répondent à la requête « A2S » (Counter-Strike,
  Garry's Mod, Rust…). Cairn trouve seul lequel, sur les quatre premiers ports du serveur.
- Un serveur éteint, un autre jeu ou un nombre caché par son propriétaire : aucune mesure, jamais un zéro. Cairn réessaie après 5 minutes, puis de
  moins en moins souvent, jusqu'à une fois par heure : un serveur rallumé peut donc apparaître avec une heure de retard.
- La machine de Cairn doit pouvoir joindre les ports de jeu (TCP et UDP). Une adresse `127.0.0.1` n'est jamais interrogée.
- Le nombre est celui que le serveur annonce : son propriétaire peut le fausser. Cairn ne garde aucun nom de joueur. Sur les jeux Steam, les bots sont retirés.
- Les serveurs apportés par une extension ne sont pas interrogés.

## Combien de temps

Chaque mesure est gardée 8 jours. La moyenne et le pic de chaque heure le sont 400 jours. MongoDB efface le reste seul.

Si Cairn est arrêté, rien n'est mesuré : le graphique montre un trou.

## Machines à surveiller

| Constat | Commence | Finit |
| --- | --- | --- |
| Processeur | 90 % en moyenne sur une heure | sous 85 % |
| Mémoire d'un hôte ou d'un conteneur | 90 % en moyenne sur une heure | sous 85 % |
| Disque presque plein | 90 % | sous 85 % |
| Processeur trop chaud, avec l'agent | 90 °C en moyenne sur un quart d'heure | sous 85 °C |
| Disque trop chaud, avec l'agent | 70 °C en moyenne sur un quart d'heure | sous 65 °C |
| Processeur ou mémoire bientôt au seuil | au rythme des quatre dernières semaines, le seuil est atteint dans 30 jours | dans plus de 45 jours |
| Disque bientôt plein | rempli à 60 % ou plus, et plein dans 30 jours à son rythme | plein dans plus de 45 jours, ou sous 60 % |

- Ce sont les valeurs de départ. Un administrateur les change dans **Réglages > Alertes > Machines à surveiller** ; un champ vide arrête cette surveillance.
  La fin suit le seuil : 5 points plus bas, ou la moitié de jours en plus. Un retour à une version plus ancienne ignore ces choix et reprend le tableau.
- **Seuils d'une seule machine** : en bas de sa page, un administrateur lui donne les siens. Elle ne suit alors plus les seuils communs, jusqu'à
  « Reprendre les seuils communs ». Ces machines sont listées dans **Réglages > Alertes**.
- La prévision du processeur et de la mémoire compare les moyennes de chaque jour sur quatre semaines, et en demande deux. Elle se tait sous 40 % de moyenne
  sur la semaine, et quand la charge monte et descend sans vraie tendance. Une prévision plus lointaine, jusqu'à un an, se lit sur la page de la machine sans rien envoyer.
- Ces machines sont en haut de la page, et partent sur les canaux d'alerte qui reçoivent « Machine saturée ou disque bientôt plein »
  (événement `capacity`). Un canal sans choix d'événements les reçoit.
- Le rythme d'un disque vient de ses 14 derniers jours et demande au moins 5 jours de mesures. C'est la médiane des écarts entre les jours :
  un nettoyage ou une grosse copie isolée ne la change pas. C'est une estimation, pas une promesse.
- Un serveur de panel saturé le dit sur sa page et dans l'API, mais n'envoie pas d'alerte : utiliser tout ce qu'on a acheté n'est pas une panne.
  Sa mémoire n'est pas prise en compte, car un serveur Java prend dès le départ tout ce qu'on lui donne.
- La mémoire d'une VM n'alerte jamais, prévision comprise : Proxmox y compte souvent le cache du système, qui se libère au besoin.
- Une machine qui ne répond plus n'est pas annoncée comme revenue à la normale.
- Au redémarrage de Cairn, un problème encore présent est annoncé de nouveau.

Retour à une version plus ancienne : elle ne connaît pas `capacity`. Décoche cet événement sur tes canaux avant, sinon elle les refuse.

## Arrêts et redémarrages

**Mes machines > Performances et logs > Arrêts et redémarrages** liste ce qui s'arrête, et met en haut ce qui s'est arrêté trois fois ou plus sans demande.
À chaque mesure, Cairn compare depuis quand la machine tourne. Quelques minutes après un arrêt, il cherche un ordre qui l'explique :

| Cause | Pterodactyl et Pelican, avec la clé client | Proxmox VE (VM et conteneurs) |
| --- | --- | --- |
| Demandé | bouton ou API du panel (arrêt, redémarrage, coupure), ou commande d'arrêt tapée dans la console | arrêt, redémarrage, migration, retour à un instantané, haute disponibilité |
| Planifié | tâche planifiée du serveur | sauvegarde `vzdump` en cours |
| Sans demande | rien de tout cela | rien de tout cela |
| Inconnue | le panel ne répond pas, ou trop d'activité pour tout lire | jeton sans `Sys.Audit` sur chaque node, ou node éteint |

- **« Sans demande » n'est pas une preuve de plantage** : un joueur peut arrêter son serveur depuis le jeu, un client éteindre sa VM de l'intérieur.
- **Points communs** : avec d'autres serveurs de la même machine, mémoire à 95 % ou plus à la mesure d'avant, toujours vers la même heure, retombé en moins d'un quart d'heure.
  Ce sont des pistes tirées des mesures, pas un diagnostic.
- Deux arrêts entre deux mesures comptent pour un, et un serveur qui retombe avant d'avoir été vu en marche n'est compté qu'une fois. Après plus de 24 heures sans mesure, Cairn ne conclut rien. Un arrêt est gardé 90 jours.
- Du journal d'activité du panel, Cairn ne lit que le moment et le type d'ordre : ni auteur ni adresse IP n'est gardé.
- Un canal réglé pour « Serveur ou machine qui s'arrête souvent sans demande » (événement `stops`) est prévenu au troisième arrêt en 24 heures, puis après une journée calme.
  Un canal sans choix d'événements le reçoit aussi. Avant de revenir à une version plus ancienne, décoche cet événement : elle ne le connaît pas.
- Ces arrêts apparaissent dans les [tickets](TICKETS.md#ce-que-cairn-sait-déjà), et l'[assistant](ASSISTANT.md) les reçoit quand la question porte sur ce serveur.
- Une extension peut donner la durée de marche de ses serveurs (`uptime_seconds`, `off`) ; la cause reste alors inconnue.

## Matériel et disques

La page d'un hôte Proxmox (**Mes machines > Machines**) montre son processeur, sa mémoire et ses disques : modèle, numéro de série, taille, usure des SSD et santé.
Cairn les relit à chaque inventaire, avec le même rôle `PVEAuditor`. Un disque qui s'annonce en panne donne l'anomalie critique `D16`, qui part en alerte ;
un SSD usé à 90 % ou plus donne `D17`.

- La santé vient du disque lui-même (SMART). Un disque peut tomber en panne sans l'avoir annoncé : garde tes sauvegardes.
- Derrière une carte RAID, Proxmox voit souvent le volume et pas les disques : leur santé est alors inconnue.
- Si Proxmox refuse ou ne répond pas à temps, les deux règles sont marquées « non évaluées » et le reste de l'inventaire est lu.

## Besoins à venir

**Machines et place › Besoins à venir** dit quand il n'y aura plus de place à vendre, et combien de machines commander.

- Cairn garde un relevé par semaine et par node de la mémoire et du disque vendus dans le panel (`room_marks`), repris au premier
  lancement des inventaires encore gardés. Il en faut quatre pour prévoir.
- Le rythme est la médiane des pentes entre les 26 dernières semaines : un gros client ou un ménage ne le fausse pas.
- Tu choisis la période (3, 6 ou 12 mois), la place à garder libre (10 % par défaut), le délai pour avoir une machine (14 jours par défaut)
  et une de tes machines comme modèle. Son coût s'affiche avec la permission `finance`.
- Un node en maintenance ne compte pas dans la place libre. Un serveur sans limite n'est pas compté dans ce qui est vendu.
- « Ce que disent les mesures » reprend les prévisions de processeur, de mémoire et de disque décrites plus haut : une machine peut manquer de
  processeur bien avant d'être vendue en entier.

## Machines à vider

**Machines et place › Machines à vider** aide à rendre une machine qui sert peu, ou à en remplacer une.

- **Peu utilisée** : moins de 20 % de processeur et de 50 % de mémoire en moyenne sur 30 jours, avec au moins sept jours de mesures. La valeur la plus haute est à côté :
  une machine calme la journée peut être chargée chaque soir.
- **Si tu en vidais une** : pour chaque node d'un panel, Cairn cherche une place à tous ses serveurs sur les autres nodes du même panel, en gardant la part libre que tu choisis.
  Il compte la mémoire, le disque et les ports. Un node en maintenance ne reçoit rien, mais peut être vidé.
- Un serveur sans limite ou de taille inconnue reste toujours de côté. Après une mise à jour de Cairn, il faut une nouvelle lecture du panel pour connaître les tailles.
- « Préparer la copie » ouvre [la page de copie](TRANSFERTS.md#cloner-ou-copier-dans-un-nouveau-serveur) avec le serveur et le node déjà choisis. Rien ne part sans confirmation, et Cairn ne supprime jamais l'ancien serveur.
- C'est un plan possible, pas forcément le meilleur : Cairn ne compare ni les processeurs, ni la distance avec les joueurs, ni les VM de Proxmox.

## API

Droit `infra` : `GET /api/v1/usage` (dernière mesure de chaque machine, avec `warnings` pour celles à surveiller) et `GET /api/v1/usage/{ref}?period=24h|7d|30d|1y`. Les joueurs sont dans `players` et `players_max`.
`GET /api/v1/stops?period=24h|7d|30d|90d&cause=unexpected|asked|planned|unknown&machine={ref}` donne les arrêts.

## Pour les clients

Un client voit les mesures de ses propres serveurs dans son espace : [PORTAL.md](PORTAL.md#mesures-des-serveurs).

## Limites

- Prometheus : essayé avec un vrai serveur et un vrai `node_exporter` jetables. `windows_exporter`, températures et ZFS : avec de fausses valeurs lues par ce vrai Prometheus. VictoriaMetrics 1.159 et Mimir 3.2 : essayés de même, avec `node_exporter`. Thanos parle la même langue mais n'a pas été essayé.
- Essayé avec un vrai Pterodactyl jetable. Proxmox : seulement avec un faux serveur, qui répond comme sa documentation.
- Températures : Proxmox ne les donne pas, il faut l'agent.
- Arrêts et redémarrages : essayés avec un vrai Pterodactyl, un vrai Pelican et de vrais conteneurs jetables. Proxmox VE : avec de fausses réponses seulement.
