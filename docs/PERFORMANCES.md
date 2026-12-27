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

## Matériel et disques

La page d'un hôte Proxmox (**Mes machines > Machines**) montre son processeur, sa mémoire et ses disques : modèle, numéro de série, taille, usure des SSD et santé.
Cairn les relit à chaque inventaire, avec le même rôle `PVEAuditor`. Un disque qui s'annonce en panne donne l'anomalie critique `D16`, qui part en alerte ;
un SSD usé à 90 % ou plus donne `D17`.

- La santé vient du disque lui-même (SMART). Un disque peut tomber en panne sans l'avoir annoncé : garde tes sauvegardes.
- Derrière une carte RAID, Proxmox voit souvent le volume et pas les disques : leur santé est alors inconnue.
- Si Proxmox refuse ou ne répond pas à temps, les deux règles sont marquées « non évaluées » et le reste de l'inventaire est lu.

## API

Droit `infra` : `GET /api/v1/usage` (dernière mesure de chaque machine, avec `warnings` pour celles à surveiller) et `GET /api/v1/usage/{ref}?period=24h|7d|30d|1y`. Les joueurs sont dans `players` et `players_max`.

## Pour les clients

Un client voit les mesures de ses propres serveurs dans son espace : [PORTAL.md](PORTAL.md#mesures-des-serveurs).

## Limites

- Prometheus : essayé avec un vrai serveur et un vrai `node_exporter` jetables. `windows_exporter`, températures et ZFS : avec de fausses valeurs lues par ce vrai Prometheus. VictoriaMetrics, Mimir et Thanos parlent la même langue mais n'ont pas été essayés.
- Essayé avec un vrai Pterodactyl jetable. Proxmox : seulement avec un faux serveur, qui répond comme sa documentation.
- Températures : Proxmox ne les donne pas, il faut l'agent.
