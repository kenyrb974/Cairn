# Performances des machines

La page **Technique > Performances** montre le processeur, la mémoire, le disque et le réseau de tes hôtes, VM, conteneurs et stockages :
maintenant, puis sur 24 heures, 7 jours, 30 jours ou un an.

## Mise en route

Rien à installer ni à régler. Branche Proxmox VE dans **Réglages > Configuration** avec un jeton en lecture seule (rôle `PVEAuditor` sur `/`),
puis laisse tourner `cairn web`. Il mesure toutes les 5 minutes ; les premiers chiffres arrivent quelques minutes après.

## Ce qui est mesuré

| | Processeur | Mémoire | Disque | Réseau |
| --- | --- | --- | --- | --- |
| Hôte | Oui | Oui | Celui du système | Oui, si Proxmox donne son historique |
| VM | Oui | Oui, telle que Proxmox la voit | Non : Proxmox ne voit pas l'intérieur | Oui |
| Conteneur | Oui | Oui | Oui | Oui |
| Stockage | | | Oui | |

- Une VM ou un hôte arrêté n'est pas mesuré : sa courbe s'arrête, elle ne tombe pas à zéro.
- Le débit d'une VM se calcule entre deux mesures. Il manque donc à la première, et après un redémarrage.
- Un stockage partagé n'apparaît qu'une fois.
- Les serveurs de Pterodactyl et Pelican ne sont pas mesurés un par un. Leur VM l'est.

## Combien de temps

Chaque mesure est gardée 8 jours. La moyenne et le pic de chaque heure le sont 400 jours. MongoDB efface le reste seul.

Si Cairn est arrêté, rien n'est mesuré : le graphique montre un trou.

## Machines à surveiller

| Constat | Commence | Finit |
| --- | --- | --- |
| Processeur | 90 % en moyenne sur une heure | sous 85 % |
| Mémoire d'un hôte ou d'un conteneur | 90 % en moyenne sur une heure | sous 85 % |
| Disque presque plein | 90 % | sous 85 % |
| Disque bientôt plein | rempli à 60 % ou plus, et plein dans 30 jours à son rythme | plein dans plus de 45 jours, ou sous 60 % |

- Ces machines sont en haut de la page, et partent sur les canaux d'alerte qui reçoivent « Machine saturée ou disque bientôt plein »
  (événement `capacity`). Un canal sans choix d'événements les reçoit.
- Le rythme d'un disque vient de ses 14 derniers jours et demande au moins 5 jours de mesures. C'est la médiane des écarts entre les jours :
  un nettoyage ou une grosse copie isolée ne la change pas. C'est une estimation, pas une promesse.
- La mémoire d'une VM n'alerte jamais : Proxmox y compte souvent le cache du système, qui se libère au besoin.
- Une machine qui ne répond plus n'est pas annoncée comme revenue à la normale.
- Au redémarrage de Cairn, un problème encore présent est annoncé de nouveau.

Retour à une version plus ancienne : elle ne connaît pas `capacity`. Décoche cet événement sur tes canaux avant, sinon elle les refuse.

## API

Droit `infra` : `GET /api/v1/usage` (dernière mesure de chaque machine, avec `warnings` pour celles à surveiller) et `GET /api/v1/usage/{ref}?period=24h|7d|30d|1y`.

## Limites

- Essayé avec un faux serveur Proxmox qui répond comme la documentation, pas encore avec un vrai.
- Les seuils ne se règlent pas encore.
- Températures, état des disques et inventaire matériel : Proxmox ne les donne pas dans ces appels.
