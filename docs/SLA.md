# Disponibilité promise (SLA)

Tu écris ce que tu promets à tes clients, Cairn le compare à ce qu'il a mesuré. Tout se passe dans
Clients › Statut et annonces, onglet « Disponibilité promise ». Le CEO et `admin` modifient ; staff, technicien et `infra` lisent.

## Mise en route

1. Ajoute des composants dans Clients › Statut et annonces ([STATUS.md](STATUS.md)). Un composant masqué au public convient aussi.
2. Crée un engagement : un nom, une disponibilité par mois (99,9 % par exemple), une date de début, les composants couverts et, si tu veux, les offres concernées.
3. Choisis ce qui compte : maintenances, perturbations, incidents déclarés. Suis ton contrat : Cairn ne le connaît pas.

4. « Publier sur la page de statut » montre à tes visiteurs le nom de l'engagement, ce que tu promets, la disponibilité du mois en cours (celle du composant le moins disponible)
   et le résultat, « Non tenu » compris. La case est décochée au départ.

La disponibilité promise vaut pour **chaque** composant, pas pour leur moyenne, et par mois civil, dans le fuseau de Cairn.

## Ce qui est compté

Disponibilité = temps disponible ÷ (temps disponible + temps de panne), arrondie vers le bas.

| Moment | Compte |
|---|---|
| Mesuré opérationnel | disponible |
| Mesuré en panne | panne |
| Perturbé | disponible, ou panne si tu coches l'option |
| Panne déclarée dans un incident | panne, dès le début écrit dans l'incident ou dès sa déclaration, selon l'option |
| Maintenance planifiée | exclue si l'option est cochée et si elle a été annoncée sur la page de statut assez tôt ; sinon, panne |
| Exclusion | exclue |
| Rien de mesuré | **à part** : jamais disponible, jamais en panne |

Si plusieurs lignes valent pour le même moment, l'ordre est : exclusion, maintenance, incident déclaré, mesure.

Une maintenance non exclue compte comme une panne, car Cairn ne mesure pas l'état pendant une maintenance.
Un composant que rien ne mesure (« Rien » dans la page de statut) n'a que ses incidents : le reste du temps est « non mesuré ».

## Résultat

| Résultat | Sens |
|---|---|
| Tenu | même si tout le temps non mesuré avait été une panne, la promesse serait tenue |
| Tenu à ce jour | pareil, mois en cours |
| Non tenu | la panne connue dépasse déjà ce qui est permis pour le mois entier |
| Mesure incomplète | trop de temps non mesuré pour trancher |

« Au pire » est la disponibilité si tout le temps non mesuré avait été une panne.

## Exclusions

Une exclusion a un début, une fin passée et une raison. Elle apparaît dans le rapport avec sa raison et son auteur. Retirée, elle ne compte plus mais reste écrite.
« Exclure », à côté d'une panne, remplit le formulaire. Pour des travaux à venir, planifie plutôt une maintenance.

## Rapports et clients concernés

Chaque mois se télécharge en CSV : par composant, et par client. La liste des clients suit l'inventaire **actuel** et les offres choisies :
un service déplacé depuis apparaît sur sa machine d'aujourd'hui. Cairn ne calcule aucun avoir et n'écrit à aucun client.

API, avec le droit `sla` (compris dans `infra`) : `GET /api/v1/sla?month=2026-12`.

## Limites

- Les mesures sont gardées 400 jours : télécharge les rapports à garder plus longtemps.
- Modifier un engagement recalcule aussi les mois passés. Pour promettre autre chose à partir d'une date, termine-le et crée-en un autre.
- Repousser la fin d'une maintenance étend aussi ce qui est exclu : la fin d'origine n'est plus connue du calcul.
- Une machine en marche dont le logiciel est planté est « opérationnelle » : déclare l'incident.
