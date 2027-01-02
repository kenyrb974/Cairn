# Cairn : suivi financier

> `finance.json` se règle aussi dans la console : Réglages › Configuration › Finances. La console gagne sur le fichier.

> Régime micro-entreprise. Principe : **suivre, pas remplacer**. Les factures restent émises par
> ClientXCMS ou WHMCS ; Cairn tient le livre des recettes, le registre des achats et calcule
> cotisations, CFE et rentabilité. Les chiffres sont des **estimations** : ils ne remplacent
> pas la déclaration URSSAF ni l'avis de CFE.

## 1. Sources

| Donnée | Origine |
|---|---|
| Encaissements | Factures payées de ClientXCMS (`GET /api/application/invoices?filter[status]=paid`, `paid_at`, `total`, `paymethod`, `invoice_number`) et de WHMCS (`GetInvoices` statut `Paid`, `datepaid`, `paymentmethod`). Remboursements en écriture négative. |
| Encaissements hors facturation | Saisie manuelle (`cairn finance add-receipt`). |
| Achats et charges | Saisie manuelle (`cairn finance add-purchase`) et charges récurrentes déclarées dans `finance.json` (nœuds, licences, domaines…). |
| Offres et nœuds | `finance.json` : offres (prix, cycle, nœud), nœuds (loyer, licence Plesk / cPanel / DirectAdmin…, IP, bande passante). |

## 2. Livre des recettes et registre des achats

Conforme aux mentions demandées par service-public.fr (F23266) :

- ordre chronologique, date d'encaissement ;
- montant, identité du client, mode de règlement, référence de la pièce (numéro de facture) ;
- totaux par trimestre (et par mois dans Cairn) ;
- **aucune modification** une fois écrit : une erreur se corrige par une écriture d'annulation.
  Chaque écriture porte l'empreinte SHA-256 de la précédente (chaînage), ce qui rend toute
  modification après coup détectable (`cairn finance verify`) ;
- conservation 10 ans : MongoDB, export CSV pour archivage.

Dans la console, l'import se fait en arrière-plan : la page **Opérations** montre où il en est, permet de l'arrêter et de reprendre ce qui manque.
L'import depuis la facturation est idempotent : une facture déjà inscrite (même source, même
numéro) n'est jamais réinscrite.

Une [extension](EXTENSION-SDK.md#donner-les-factures-et-les-paiements) peut aussi apporter les factures d'un autre logiciel, si tu lui donnes
`payments:provide`. Elles suivent le même chemin : livre, impayés, prévisions, contrôles. Seul `cairn web` les lit, pas `cairn finance sync`.
Quand une facturation est retirée, ses factures à payer quittent la liste à la lecture suivante ; ce qui est dans le livre y reste.

## 3. Calculs

Tous les taux sont dans `finance.json`, avec des valeurs par défaut 2026 tirées de
service-public.fr (vérifiées le 13/12/2026) :

| Activité (micro-entreprise) | Cotisations | Avec versement libératoire |
|---|---|---|
| Prestations de services BIC (hébergement) | 21,2 % | 22,9 % |
| Vente de marchandises | 12,3 % | 13,3 % |
| Libérale non réglementée BNC | 25,6 % | 27,8 % |
| Libérale réglementée Cipav | 23,2 % | 25,4 % |

- **Cotisations du mois** = CA encaissé du mois × taux (ACRE : taux réduit si configuré).
- **CFE** : exonérée si CA N-2 ≤ 5 000 € et la première année ; base réduite de 50 % la
  deuxième année. Sinon : base minimum de la commune (tranches selon CA N-2) × taux communal,
  + taxe CCI 1,12 % de la base + 1 % de frais. Comme la commune fixe base et taux, Cairn
  prend soit le montant de ton dernier avis, soit base + taux. Provision lissée sur 12 mois.
- **Charges du mois** = charges récurrentes (nœuds, licences) + achats du mois.
- **Résultat du mois** = CA − cotisations − provision CFE − charges.
- **Seuil de rentabilité** = charges fixes ÷ (1 − taux de cotisations − taux de charges
  variables). Affiché en € de CA mensuel et en nombre de clients au panier moyen.
- **Plafonds** : alerte à l'approche du plafond micro (services BIC) et du seuil de
  franchise de TVA, valeurs configurables.

## 4. Rapport mois par mois (`cairn finance report`)

Une ligne par mois : CA, cotisations, CFE, charges, résultat, cumul, écart au seuil.
Filtres : période (`-from`, `-to`, `-year`), source de facturation, offre, nœud, catégorie
de charge. Sortie tableau, JSON ou CSV.

Par nœud : CA des services rattachés à ce nœud (via les liens service ↔ serveur ↔ nœud
de l'inventaire) moins le coût du nœud et de sa licence : rentabilité par machine. Le coût d'un VPS ou d'une
machine saisi à la main dans la console compte de la même façon : ne le déclare pas une seconde fois dans les réglages des finances.

## 5. Échéances, impayés et règlements

Cairn **note** les paiements, il n'en fait aucun : tu paies sur le site de l'URSSAF, des impôts ou du
fournisseur, puis tu l'inscris avec « Noter le paiement ».

```json
"dues": {"contributions": "quarterly", "since": "2026-10-01", "method": "card", "account": "Shine", "cfe": true}
```

| Champ | Sens |
|---|---|
| `contributions` | `monthly` ou `quarterly`, selon ton choix à l'URSSAF ; vide = pas d'échéances URSSAF |
| `since` | date à partir de laquelle Cairn suit : ce qui était à payer avant n'apparaît pas en retard |
| `method`, `account` | proposés d'avance dans le formulaire de paiement |
| `cfe` | suit l'échéance CFE du 15 décembre |

- **URSSAF** : 30 avril, 31 juillet, 31 octobre et 31 janvier au trimestre ; dernier jour du mois suivant au mois.
  Première déclaration après la création : elle regroupe le trimestre de création et le suivant (au mois : le mois
  de création et les trois suivants). Le montant est l'estimation de la section 3 ; note celui que l'URSSAF a demandé
  et coche « Tout est réglé ».
- **Dates qui tombent un week-end** : les sources se contredisent sur un report, Cairn garde donc la date de base, la plus prudente.
- **CB** : l'URSSAF accepte la carte bancaire ou le télépaiement SEPA ; les conditions dépendent de ton compte (mandat actif, déclaration mensuelle).
- **Fournisseurs** : une fois, ou répété chaque mois, trimestre ou année. « Déjà prévue dans tes charges » évite de compter deux
  fois un loyer ou une licence qui y figure.
- Le paiement d'une cotisation ou d'un impôt est une écriture de type `levy` : visible dans le livre et les règlements, mais pas
  déduite du résultat, qui contient déjà l'estimation.
- Annuler l'écriture d'un paiement remet l'échéance à payer. Un formulaire envoyé deux fois n'inscrit qu'un paiement.
- **Impayés clients** : ClientXCMS (`pending`, `failed`) et WHMCS (`Unpaid`), lus par `finance sync`, la tâche `finance_sync` ou
  « Relire la facturation ». Si une source ne répond pas, la dernière liste lue reste affichée avec l'erreur.
  Ces lectures suivent la documentation et le code publics ; elles n'ont pas été essayées sur une vraie installation.
- Les pénalités de retard ne sont pas calculées : Cairn ne sait pas si un client est un professionnel.

## 5 bis. Dossier du mois

**Comptabilité › Rentabilité et prix › Dossier du mois** réunit un mois dans une archive, pour toi ou ton comptable :

- `rapport.html`, à lire ou à imprimer sans Cairn : résultat comparé au mois d'avant et à l'année d'avant, recettes par offre, résultat par machine, achats, clients et services, impayés, disponibilité promise, incidents ;
- des tableaux CSV : `recettes.csv`, `achats.csv`, `cotisations.csv`, `rentabilite.csv` (douze mois), `impayes.csv`.

Choisis ce qu'il contient en bas de la page. La tâche **Dossier du mois** (`monthly_file`) te prévient chaque mois sur tes alertes, sans montant. Avec `tasks.json`, elle écrit aussi l'archive dans `reports_dir`.

Un programme peut le prendre avec un jeton qui a le droit `finance` :

```sh
curl -fOJ -H "Authorization: Bearer $CAIRN_TOKEN" "https://cairn.exemple.fr/api/v1/finance/monthly.zip?month=2026-11"
```

À savoir :

- les impayés sont ceux du jour où le dossier est fait, pas ceux de la fin du mois ;
- clients, disponibilité et incidents n'y sont que si ton rôle ou ton jeton peut les lire ;
- un paiement qui couvre plusieurs offres est compté à part, « Plusieurs offres à la fois » ;
- le dossier est en français, quelle que soit la langue de la console ;
- c'est un document de suivi : il ne remplace ni ta comptabilité, ni tes déclarations.

## 6. Relevés bancaires (Shine, Vivid Business)

Cairn ne se connecte à aucune banque : tu exportes un relevé, tu l'importes dans **Comptabilité › Banque**.

| Banque | Où l'exporter | Format |
|---|---|---|
| Shine | Comptabilité › Générer un export comptable | OFX |
| Vivid Business | Transactions › Export › Statements | CAMT.053 (XML) |

Ces deux formats sont des standards, donc ceux d'autres banques devraient passer aussi. Ils ont été testés avec des fichiers
fictifs écrits d'après les normes, pas encore avec un vrai export de Shine ou de Vivid.

- Une opération est **dans le livre** quand une écriture a le même montant, à 5 jours près. Pour une recette payée par carte ou
  PayPal, il faut aussi le nom du client : ces paiements arrivent groupés, et les mêmes prix reviennent souvent.
- Sinon Cairn propose l'échéance ou la facture probable. « Noter le paiement » et « Inscrire » ouvrent le formulaire déjà
  rempli (montant, date, moyen, compte) ; rien n'est écrit dans le livre sans ta validation.
- « Ignorer » sert aux virements entre tes comptes et aux versements groupés (Stripe, PayPal).
- Importer deux fois la même période n'ajoute rien. « Retirer » enlève les lignes d'un relevé, jamais les écritures du livre.
- Ni le fichier ni l'IBAN ne sont conservés. Les opérations en attente ou dans une autre devise que l'euro sont laissées de côté.
- Fichier de 5 Mo et 20 000 opérations au plus.

## 7. Prix des offres et cotisations à déclarer

**Comptabilité › Offres et prix** part de ce qu'une offre coûte et donne le prix à demander :

```
coût  = part de la machine + part des charges récurrentes + coût propre à l'offre
prix  = (coût × (1 + marge) + frais fixes de paiement) ÷ (1 − cotisations − part variable)
```

- **Part de la machine** : taille de l'offre ÷ « Go à vendre » de la machine (`capacity_gb`). C'est la mémoire que tu comptes vendre,
  ou l'espace disque pour de l'hébergement web : l'offre et sa machine doivent utiliser la même unité.
- **Part des charges récurrentes** : répartie entre les machines selon leur coût. Vendre tous les Go prévus couvre donc toutes les charges ;
  en vendre moins laisse un manque, d'où l'intérêt d'une capacité réaliste. Une machine sans coût ne porte aucune charge.
- **Arrondi** : au centime, au ,49 ou ,99 supérieur, ou au ,99 supérieur.
- **Calculé ou forcé** : un prix calculé suit les charges, la marge et le taux de cotisations ; un prix forcé ne bouge que si tu le changes.
  Quand un réglage change des prix calculés, Cairn donne la liste juste après l'enregistrement.
- **ACRE** : avant sa fin, la page montre les prix au taux suivant. « Essayer » calcule avec une autre marge ou un autre taux, sans rien enregistrer.

Exemple : coût 5 €, marge 30 %, frais 0,20 € et 1 % : 7,58 € à 10,6 % de cotisations, donc 7,99 € ; 8,06 € à 15,9 %, donc 8,49 €.

```json
"pricing": {"margin": 30, "payment_fee": "0,20", "rounding": "49_99"},
"nodes":  [{"name": "eu1", "rent": "64,99", "capacity_gb": 64}],
"offers": [{"name": "Minecraft 6 Go", "node": "eu1", "size_gb": 6, "price_mode": "calculated"},
           {"name": "FiveM 8 Go", "node": "eu1", "size_gb": 8, "price": "17,99", "margin": 40, "extra_cost": "1"}]
```

Cairn **n'écrit pas** ces prix dans la facturation. La CFE, les achats ponctuels et l'impôt hors versement libératoire ne sont pas dans le coût.
API : `GET /api/v1/finance/prices`.

**Comptabilité › Cotisations** donne, par période, le chiffre d'affaires à déclarer à l'URSSAF, le taux, l'estimation et la date limite
(réglage `dues`, section 5). La déclaration reste à faire sur le site de l'URSSAF.

**Rentabilité › Retour sur tes frais** divise ce qu'il reste à récupérer depuis la première écriture du livre par le résultat moyen des
trois derniers mois terminés.

## 8. Factures et remboursements

**Comptabilité › Factures** réunit les factures payées (livre des recettes) et celles à payer (dernière lecture de la facturation).
Cairn n'en crée pas : ta facturation le fait déjà, à la main aussi, avec une seule numérotation.
API : `GET /api/v1/finance/invoices`.

**Rembourser**, à côté d'une recette ou d'une facture payée, note un remboursement partiel ou total déjà fait ailleurs. C'est une recette
négative, liée à celle d'origine (`refunds`, colonne `rembourse` du CSV) :

- le chiffre d'affaires et l'estimation des cotisations baissent, le mois du remboursement ;
- le total rendu ne dépasse jamais la recette, et un formulaire envoyé deux fois n'inscrit qu'un remboursement ;
- pour annuler une recette remboursée, annule d'abord ses remboursements ;
- si la facturation signale ensuite un remboursement total, Cairn n'inscrit que ce qui n'était pas encore rendu.
  Si tu annules après coup l'un des remboursements partiels, la relecture ne comble pas l'écart : inscris le reste avec « Rembourser ».

Dans **Banque**, une sortie d'argent vers un client déjà payeur est proposée comme « Remboursement probable » : même nom, et montant
inférieur ou égal à ce qu'il reste de sa dernière recette de moins d'un an. Un remboursement fait par Stripe ou PayPal n'apparaît pas à
part sur un relevé : note-le depuis la facture.

Un avoir laissé sur le solde du client dans la boutique ne rend pas d'argent : il ne s'inscrit pas.

## 9. Trésorerie

**Comptabilité › Rentabilité et prix › Trésorerie** estime le solde de tes comptes à la fin de chaque mois, sur 3, 6 ou 12 mois, et le
jour où il sera au plus bas. Rien n'est écrit. API : `GET /api/v1/finance/forecast`.

```json
"cash": {"balance": "1250,40", "on": "2026-12-20", "floor": "300"}
```

Le point de départ est ce solde, mené à aujourd'hui avec les écritures du livre datées d'après ce jour. Les charges des réglages qui ne
sont pas dans le livre sont comptées comme payées le 1er de chaque mois. Sans solde, seule la pente de la courbe a un sens.

| Mouvement | D'où il vient |
|---|---|
| Renouvellements | services actifs, au montant de leur dernier paiement et à leur rythme (mois entre ce paiement et l'échéance) ; jamais payé : le prix de l'offre liée au produit |
| Factures attendues | factures ouvertes à leur date limite ; en retard : dans 30 jours ; plus de 60 jours de retard : pas comptées |
| Charges | machines et charges récurrentes, le 1er du mois ; une échéance répétée « déjà prévue » donne sa vraie date |
| Factures à payer | échéances saisies dans « À payer » |
| Achats habituels | moyenne des trois derniers mois terminés, sans les achats prévus ni ceux d'une échéance |
| Cotisations, CFE | mêmes règles que « À payer », avec les recettes prévues en plus |

**Version prudente** : une part des services s'arrête chaque mois, mesurée sur les six derniers mois par la page Croissance (5 % tant
qu'il n'y a pas deux mois à comparer), et les factures en retard ne rentrent pas. Aucun nouveau client n'est supposé.

## 10. Contrôles de facturation

**Comptabilité › Factures clients › Contrôles** compare les services, les factures ouvertes et le livre. Cairn signale, il ne corrige
rien : la facturation reste la référence. API : `GET /api/v1/finance/checks`.

| Code | Ce qui est signalé |
|---|---|
| F01 | service suspendu, alors qu'il a été payé et que son échéance est à venir |
| F02 | service actif, échéance passée de plus de 7 jours, sans facture ouverte ni paiement depuis |
| F03 | service actif, facture en retard de plus de 15 jours |
| F04 | service actif depuis plus de 35 jours, jamais payé ni facturé |
| F05 | deux paiements égaux du même service à 3 jours d'écart au plus, sans que l'échéance ait avancé des deux |
| F06 | deux factures ouvertes de même montant pour la même échéance |
| F07 | facture ouverte pour un service arrêté |
| F08 | prix payé par mois à plus de 10 % de celui de l'offre liée au produit |

Une source dont les services n'ont pas pu être lus n'est pas contrôlée ; sans ses impayés, seuls F01, F05 et F08 le sont. La page le dit.
F04 se tait si le livre a commencé après le service, ou si le client a des paiements sans service indiqué.

## 11. Résiliations et simulation

**Clients › Résiliations** montre les services qui se sont arrêtés sur 6, 12 ou 24 mois : comment (résilié, non renouvelé, effacé), au bout
de combien de temps, dans quelles offres, et ce qu'il reste des services commencés chaque mois. La page lit les relevés mensuels de
Croissance. Un arrêt est donc connu au mois près, et les arrêts d'avant le premier relevé ne le sont pas. Le revenu perdu vient du dernier
paiement connu ; il est réservé à la permission `finance`. La raison du client n'est pas connue.

**Rentabilité et prix › Simulation** essaie un prix ou une promotion sur une offre, sans rien enregistrer. « Te laisse » : le prix moins les
cotisations, les frais de paiement et le coût propre à l'offre, sans la machine ni les charges, qui ne changent pas avec un client de plus.

| Résultat | Calcul |
|---|---|
| Clients que tu peux perdre, ou à gagner | nombre de clients pour lequel le nouveau prix laisse autant qu'aujourd'hui |
| Coût de la remise | ce qu'un nouveau client laisse en moins pendant la promotion |
| Nouveaux clients à gagner en plus | part à ajouter pour rembourser la remise, sur la durée moyenne d'un client (100 / perte par mois, 60 mois au plus) |
| Mois par mois | clients actuels et nouveaux, moins la perte mensuelle, sur 12 mois |

La perte mensuelle vient des relevés, les arrivées des trois derniers mois terminés. La réaction des clients au prix n'est jamais devinée :
elle se saisit.

## 12. Rentabilité par machine

**Rentabilité et prix › Par machine** met en face ce que paient les services actifs d'une machine et ce qu'elle coûte, par mois. API :
`GET /api/v1/finance/machines`.

- Un service compte pour son dernier paiement, ramené au mois ; jamais payé, pour le prix de son offre.
- Sa machine est celle de son serveur, par le node choisi dans les finances. Sans serveur relié (hébergement web), c'est celle de son offre.
- Il te reste : ce revenu, moins les cotisations, les frais de paiement, le coût propre aux offres, la machine et sa part des charges
  générales, partagées selon le coût de chaque machine. La CFE n'est pas comptée.
- Clients à ajouter : combien de clients semblables à ceux déjà là il faut pour payer la machine.
- « Même pleine, elle perd de l'argent » : aux prix d'aujourd'hui, toute sa mémoire vendue ne suffirait pas. Cairn ne le dit qu'à partir de
  20 % de mémoire vendue, sans serveur illimité ni montant inconnu.
- En ouvrant une machine : ses services, et ses douze derniers mois d'après le livre, où un paiement annuel compte dans son mois.

### Par offre, catégorie et service

**Rentabilité et prix › Par offre** partage le coût des machines entre leurs services, et dit ce que chacun te laisse. API : `GET /api/v1/finance/offers`.

- **Part de machine** : la mémoire du serveur du service (ou la taille de son offre, sans serveur relié) sur les « Go à vendre » de la machine, sinon sur la mémoire
  vendable du node. Les charges générales suivent la même part. Une machine vendue au-delà de sa taille n'est payée qu'une fois.
- **Place non vendue** : ce que coûtent la place libre, les services suspendus et les serveurs sans service. Elle est à part : une offre n'est pas accusée d'un manque de clients.
- **Catégorie** : un mot libre donné à chaque offre dans les finances (jeux, web, VPS). Une version de Cairn plus ancienne refuse un `finance.json` qui contient `category`.
- Sans taille connue, un service n'a pas de part de machine : la page le compte, et son résultat est trop beau.

**Besoins à venir**, dans Machines et place, dit quand il faudra une machine de plus : voir [PERFORMANCES.md](PERFORMANCES.md).

## 13. Limites connues

### Paymenter

L'API de Paymenter (1.6.3) ne donne ni la date ni le moyen d'un paiement, ni ce qui a déjà été payé d'une facture. Cairn n'en tire donc
ni recettes, ni impayés : importe ton relevé bancaire (section 6), saisis-les, ou écris une extension qui apporte les factures.
Les services et leurs offres comptent normalement dans les prix et la rentabilité.

### ClientXCMS

- Une facture payée avec le solde du client n'est pas une recette : l'argent est entré avant, avec son dépôt, dont la facture est au livre. L'import dit combien
  il en laisse. De même, seul le reste payé autrement compte quand une partie vient du solde. Un solde ajouté à la main dans ClientXCMS, après un virement par exemple,
  n'a pas de facture : inscris cette rentrée avec une saisie.
- Jusqu'à la v0.2.0-beta.2, ces factures étaient inscrites, donc comptées deux fois si le dépôt l'était aussi. Le livre ne change pas tout seul : cherche
  le moyen de paiement « Solde client » et annule celles qui font double emploi.
- Sans recette à son nom, un service payé avec le solde prend le prix de son offre dans les revenus mensuels, et n'a pas de recette dans la rentabilité de sa machine.

### FOSSBilling

- Est une recette : chaque transaction traitée avec un montant, à la date de paiement de la facture. Un dépôt compte quand le client le verse ;
  la facture qu'il paie ensuite avec son solde ne compte pas une deuxième fois.
- Une facture marquée payée à la main avec Stripe ou PayPal n'a pas de transaction : inscris-la avec une saisie. Avec le moyen « Custom »,
  FOSSBilling crée la transaction et Cairn la lit.
- Un remboursement arrive par son avoir ou sa facture négative. Avec le réglage « manual », celui de départ dans FOSSBilling, rien n'est gardé : inscris-le avec « Rembourser ».
- Une facture payée en partie reste à payer pour le reste, et chaque versement est une recette.
- Les autres monnaies sont converties dans la monnaie principale de FOSSBilling, au taux gardé sur la facture payée, sinon au taux du jour. Cette monnaie doit être l'euro.
- Les dates sont celles de FOSSBilling, à l'heure UTC sauf réglage contraire : un paiement reçu juste après minuit peut porter la veille.

### Autres limites

- Le livre est en euros. Une facture ClientXCMS ou WHMCS dans une autre monnaie n'est ni convertie, ni inscrite, ni comptée dans les impayés :
  l'import dit combien il en laisse. Inscris-la à la main, avec son montant en euros.
- Si tu annules à la main la recette d'une facture importée, puis que la facture est remboursée, le remboursement est quand même inscrit : annule-le aussi.
- Un remboursement partiel n'arrive pas tout seul : l'API de ClientXCMS ne donne pas les avoirs (vérifié dans le code de la version 2.17.2).
  Inscris-le avec « Rembourser », section 8.
- Aucun remboursement WHMCS n'est importé, même total : inscris-le de la même façon.
- L'ordre des numéros suit l'ordre d'inscription ; l'affichage du livre est trié par date
  d'encaissement. Un paiement importé en retard reçoit donc un numéro plus grand qu'un paiement
  postérieur : c'est visible et assumé.
- Les dates WHMCS sont prises telles quelles (heure du serveur WHMCS), celles de ClientXCMS
  sont converties dans le fuseau `-tz` (Europe/Paris par défaut).
- Plafond micro (services) 83 600 € et franchise TVA services 37 500 € (seuil majoré 41 250 €),
  d'après economie.gouv.fr : valeurs à garder à jour dans `finance.json`.

## 14. Hors périmètre

Émission de factures, TVA collectée et déclarations : ce sont les rôles de la facturation et
de l'URSSAF. Les statuts au réel (EI, SASU, EURL) demandent un autre modèle de calcul et
viendront après si besoin.
