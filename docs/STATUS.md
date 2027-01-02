# Page de statut, annonces, maintenances et incidents

La page de statut est sur `/statut`. Elle est **privée** (il faut un compte) tant que tu ne l'as pas publiée
dans Communication › Page de statut. Publiée, elle se lit sans compte ; le reste de la console demande toujours un compte.

## Mise en route

1. Dans Réglages › Configuration › Tâches automatiques, choisis un rythme court (toutes les 5 minutes) pour « Relire les systèmes ». L'état suit cet inventaire.
2. Dans Communication › Page de statut, ajoute des composants. Tu écris le nom que voient les visiteurs, puis ce que Cairn vérifie pour connaître son état.
3. Un nouveau composant est visible par défaut. Dans le tableau, « Masquer » et « Afficher » changent cela en un clic, et les flèches changent l'ordre.
4. Regarde le résultat sur `/statut`, puis coche « Page publique ». Si la page est en ligne mais que rien n'y est affiché, la console te le signale.

## Ce qui est mesuré

| Ce que Cairn vérifie | Opérationnel | En panne | Non mesuré |
|---|---|---|---|
| Panel, facturation, hyperviseur | l'API répond | pas de réponse, ou erreur 5xx | l'API répond mais refuse (jeton, droits, certificat) |
| Hôte Proxmox | en ligne | hors ligne | absent de l'inventaire |
| Node de panel | sa VM Proxmox est en marche | sa VM est arrêtée | aucune VM à son nom (même règle que D10) |
| VM ou conteneur | en marche | arrêté ou en pause | absent de l'inventaire |
| Tunnel Cloudflare | `healthy` | `down` (`degraded` : perturbé) | `inactive` |
| Adresse surveillée | elle répond comme attendu (plus lente que ta limite : perturbé) | deux échecs de suite | Cairn est arrêté, ou n'a plus Internet |
| Rien | par défaut | selon les incidents déclarés | |

Dans le doute, l'état est « non mesuré », jamais « en panne » ni « opérationnel ». C'est aussi le cas quand
l'inventaire est trop vieux : plus de 3 fois l'intervalle de `-refresh` (10 minutes au moins), ou plus d'une heure sans `-refresh`.

Cairn n'interroge pas les nodes directement : une VM en marche dont Wings est planté reste « opérationnelle ».
Déclare alors un incident, ou fais vérifier au composant une adresse surveillée, qui est contactée pour de vrai.

## Adresses surveillées

Réseau › Domaines, onglet « Surveillance » : Cairn contacte chaque minute les adresses que tu choisis (200 au plus) et prévient quand elles ne répondent plus.

| Type | Ce qui est vérifié |
|---|---|
| Page web (HTTP) | la page finit sur un code de réussite, ou sur le code que tu écris ; le certificat est valable ; le texte attendu y est (dans le premier Mio) |
| Port (TCP) | la connexion s'ouvre. Rien n'est envoyé |
| Nom (DNS) | A, AAAA, MX, TXT ou NS : il y a une réponse, et la tienne en fait partie si tu l'écris. Tu peux choisir le serveur DNS |

- **Deux échecs de suite** font une panne : l'alerte « Adresse surveillée en panne » part une à deux minutes après la coupure. Un canal créé avant cette version doit cocher cet événement.
  Rien ne part pendant une maintenance d'un composant qui vérifie cette adresse. Une adresse seulement lente est « perturbée », sans alerte.
- **D'où** : de la machine de Cairn. Installé chez toi, il ne voit pas une coupure entre Internet et chez toi : garde un service extérieur pour ça.
- **Cairn coupé d'Internet** : quand plus aucune adresse d'Internet ne répond, Cairn essaie d'ouvrir une connexion vers trois serveurs publics (1.1.1.1, 8.8.8.8 et 9.9.9.9, port 443). Si aucun ne répond, l'état est « non mesuré », pas « en panne ».
- **Qui** : seul un compte qui peut changer les réglages choisit les adresses, car une vérification dit si un port de ton réseau est ouvert. Tout compte qui voit le réseau lit les résultats.
- Pas de port UDP (Minecraft Bedrock, certains jeux) : sans parler la langue du jeu, un silence ne dit rien.

## Disponibilité

`cairn web` note l'état de chaque composant toutes les minutes. La disponibilité sur 90 jours est
le temps sans panne divisé par le temps mesuré :

- une perturbation compte comme du temps disponible, une panne non ;
- une maintenance en cours ne compte pas ;
- le temps non mesuré, ou pendant lequel Cairn était arrêté plus de 5 minutes, ne compte pas ;
- le chiffre est arrondi vers le bas : une panne ne s'affiche jamais « 100 % ».

Un incident déclaré après coup ne change pas les mesures passées. Les mesures sont gardées 400 jours.
Pour comparer à ce que tu as promis, avec des exclusions : [SLA.md](SLA.md).

### Services et pannes mesurées

Les composants d'un même groupe partagent une ligne de 90 traits, un par jour, qui montre le pire d'entre eux ; son pourcentage réunit tout le temps mesuré du groupe.
« Voir chaque service » donne sa ligne à chacun (`/statut?services=detail`). Plus la partie colorée d'un jour est haute, plus le problème a duré : moins de 10 minutes, moins d'une heure, moins de 4 heures, ou plus.

« Pannes mesurées » liste, plus bas, ce que Cairn a vu tomber, même sans incident déclaré : date, composants publics touchés, durée. Les pannes qui se chevauchent, ou qui se suivent à moins de
5 minutes, font une seule ligne. Le titre d'un incident public du même moment et du même composant s'y ajoute. Décocher « Disponibilité globale » retire aussi cette liste.

### Disponibilité globale

Un tableau en haut de la page réunit les composants publics sur 24 heures, 7, 30 et 90 jours et 12 mois. Il suit les règles ci-dessus :

| Colonne | Sens |
|---|---|
| Disponibilité | temps sans panne de tous les composants publics, divisé par leur temps mesuré, au millième |
| Temps disponible, indisponible | moyenne par composant mesuré, sur le temps mesuré seulement |
| Pannes, durée moyenne | pannes **mesurées** ; deux composants en panne au même moment font une seule panne |
| Temps de réponse | moyenne des réponses des adresses surveillées. La colonne n'apparaît que si un composant public en vérifie une |

« Mesuré depuis le » apparaît quand les mesures commencent après le début de la période : au premier jour, « 12 mois » ne couvre qu'un jour, et la page le dit.
Les temps de réponse sont notés à partir de cette version ; il n'y en a pas pour les jours d'avant.

Pour écrire aussi ce que tu promets, coche « Publier sur la page de statut » dans un engagement ([SLA.md](SLA.md)). Rien n'est publié sans cela.

## Ce que la page montre aussi

Dans Communication › Page de statut, bloc « Page » :

| Case | Au départ | Montre |
|---|---|---|
| Disponibilité globale | cochée | le tableau ci-dessus |
| Chiffres clés | décochée | composants publics opérationnels, serveurs des panels (hors suspendus), hôtes Proxmox en ligne. Avec un inventaire trop vieux, seul le premier reste |
| Statistiques techniques | décochée | processeur, mémoire, stockage et réseau des nodes et des VM qui sont des composants publics : maintenant, moyenne et maximum sur 24 heures et 30 jours. Des pourcentages et des débits, sous le nom du composant ; il faut des [mesures](PERFORMANCES.md) |

« Adresse de ton site » met un lien en haut, à côté de ton logo et de ton nom ([DISTRIBUTION.md](DISTRIBUTION.md)).
Les incidents et maintenances passés remontent à 90 jours, et à 12 mois avec le bouton en bas de page.

## Annonces, maintenances, incidents

Tout se passe dans Communication › Annonces et incidents, avec le rôle CEO, staff, technicien ou `infra`. Chaque publication est interne ou publique.

- **Annonce** : date de début et de fin facultatives.
- **Maintenance** : début et fin prévus. Elle passe seule de « prévue » à « en cours » puis « terminée ». La fin peut être repoussée dans un suivi.
- **Incident** : effet (perturbation ou panne), composants touchés, étapes (analyse, cause identifiée, surveillance, résolu). « Résolu » le ferme.
- **Machines concernées** : depuis la page d'une machine, « Déclarer un incident » ou « Planifier une maintenance » ouvre le formulaire avec cette machine
  et les composants qui en dépendent. Le formulaire permet aussi d'en choisir dans la liste. L'incident apparaît ensuite sur sa page, sur ce qui la porte et sur ce qu'elle porte. Le nom de la machine reste dans
  la console : ni la page publique ni l'espace client ne le montrent, et l'API ne le donne qu'avec le droit `infra`.
  Un composant qui mesure une machine l'ajoute aussi. L'espace client peut dire à chacun lesquels de ses services sont touchés
  ([PORTAL.md](PORTAL.md#incidents-qui-touchent-un-service)).

L'option « bandeau » l'affiche en haut de la console pour tous les comptes. Sur la page publique, seules les annonces
vont en bandeau : les incidents et maintenances en cours y sont déjà en tête.
Un texte publié ne se modifie pas, la suite s'écrit dans le suivi. Chaque changement est inscrit au journal.

## Centre d'incidents

Clients › Statut et annonces, onglet « Centre d'incidents », suit chaque panne jusqu'à son bilan. On y déclare les mêmes incidents que dans « Annonces et incidents » : il n'y a qu'un endroit où annoncer une panne.

- **Pannes mesurées sans incident** : celles des 7 derniers jours, de 5 minutes au moins. En cours, « Déclarer » ouvre le formulaire rempli. Finie, « Ouvrir un dossier interne » crée un incident interne avec le début et la fin mesurés ; rien n'est publié.
- **Chronologie** : déclaration, suivis, états mesurés, notes internes, arrêts sans demande des machines et serveurs touchés ([PERFORMANCES.md](PERFORMANCES.md)) et, pour qui lit l'historique, les actions faites depuis Cairn.
- **Clients à prévenir** : clients des machines touchées, d'après l'inventaire du début de l'incident s'il est encore gardé. Cairn trouve les machines d'un node ou d'une VM ;
  pour un panel, une facturation ou un tunnel, ajoute-les à la main. Celles choisies à la déclaration sont déjà là. Les adresses et le dernier texte sont à coller dans ton logiciel d'e-mail : **Cairn n'envoie rien à cette liste**.
  Une machine ajoutée là vaut aussi pour l'espace client : si l'incident est public et si tu l'as permis, ses clients le voient ([PORTAL.md](PORTAL.md#incidents-qui-touchent-un-service)).
- **Bilan** : cause, détection, solution, leçons et suites à donner. Il se télécharge en Markdown, sans nom de client, et n'est jamais publié.
  Avec l'[assistant IA](ASSISTANT.md) allumé, « Préparer un brouillon avec l'IA » propose un texte pour les cases vides, des suites à cocher et un résumé pour les clients.
  Tu relis le texte masqué avant l'envoi, puis le brouillon avant de l'enregistrer. Le résumé est à copier : Cairn ne le publie pas, et signale une adresse IP, une machine ou un e-mail de client qu'il y reconnaît.

Avec un canal d'alerte réglé pour « Incident, ou panne sans incident déclaré », l'équipe est prévenue quand un composant est en panne
depuis 5 minutes sans incident, puis à la fin, et à chaque incident si « Prévenir l'équipe » est coché. Un canal créé avant cette version doit cocher cet événement.

## Ce que la page publique ne montre pas

- La page est construite à partir des seuls noms et textes marqués publics. Les mesures, identifiants, auteurs et messages d'erreur des sources n'y arrivent pas.
- Le nom d'un composant masqué touché par un incident public n'est pas publié.
- Cairn refuse d'enregistrer un texte public qui contient une adresse IP, le nom d'hôte d'un node ou l'e-mail d'un client.
  Il ne reconnaît pas les noms de personnes : relis-toi.

Derrière un reverse proxy, n'ouvre au public que `/statut`, `/static/`, `/marque/` (ton logo, tes couleurs et tes polices)
et `/langue/` (le lien Français / English) :

```nginx
server {
    server_name statut.example.com;
    location = / { return 302 /statut; }
    location = /statut { proxy_pass http://127.0.0.1:8080; proxy_set_header Host $host; }
    location /static/  { proxy_pass http://127.0.0.1:8080; }
    location /marque/  { proxy_pass http://127.0.0.1:8080; }
    location /langue/  { proxy_pass http://127.0.0.1:8080; }
    location / { return 404; }
}
```

La lecture est partagée entre visiteurs pendant 15 secondes : une foule ne charge pas MongoDB.

## Langue

La page suit la langue de la console (`-lang`), et chaque visiteur peut changer. Tes noms et textes ne sont jamais traduits.

## API

Lecture avec le droit `infra` : `GET /api/v1/status-page` et `GET /api/v1/notices` (filtres `kind` et `phase`).
`availability` y reprend le tableau de disponibilité globale.
Elles donnent aussi les éléments internes : ne sers pas leur réponse au public telle quelle.
