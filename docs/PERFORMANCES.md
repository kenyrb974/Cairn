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

## API

Droit `infra` : `GET /api/v1/usage` (dernière mesure de chaque machine) et `GET /api/v1/usage/{ref}?period=24h|7d|30d|1y`.

## Limites

- Essayé avec un faux serveur Proxmox qui répond comme la documentation, pas encore avec un vrai.
- Pas encore d'alerte ni de prévision à partir de ces mesures.
- Températures, état des disques et inventaire matériel : Proxmox ne les donne pas dans ces appels.
