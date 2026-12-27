# Cairn : document de conception (v1)

> Statut : document de référence, tenu à jour avec le code. Avancement et suite : [ROADMAP.md](ROADMAP.md).
> Langage retenu : **Go** (bibliothèque standard en priorité, binaire unique).

## 1. Objectif et périmètre

Cairn relie des systèmes existants sans les remplacer. Chaque système reste maître de ses données ; Cairn lit, compare et, sur confirmation, déclenche des actions.

**Dans la v1**

1. Inventaire en lecture seule : clients, services, serveurs, nœuds, IP.
2. Rapport d'écarts entre facturation, panels et réseau.
3. Actions synchronisées : suspendre et réactiver un service, avec confirmation explicite et journal d'audit.

**Hors v1** : provisionnement, interface de facturation, agent sur les nœuds, lecture du pare-feu (nftables), adaptateur IPAM.

**Forme de la v1** : une commande en ligne `cairn` (inventaire, écarts, actions), puis une console web et une API sur le même noyau, qui agissent avec les mêmes confirmations. Voir la décision D1.

## 2. Ce que les API exposent réellement

Relevé fait le 13/12/2026 dans la documentation officielle ou le code source. Les lignes marquées « à vérifier » doivent être confirmées sur une vraie instance avant d'écrire l'adaptateur.

| Système | Authentification | Lecture utile | Suspendre / réactiver | Droits minimaux |
|---|---|---|---|---|
| **Pterodactyl** | `Authorization: Bearer ptla_…` (clé Application) | `GET /api/application/servers?include=allocations,user,node` (paginé, `per_page` ≤ 100), `/users`, `/nodes`, `/nodes/{id}/allocations` | `POST /api/application/servers/{id}/suspend` et `/unsuspend` (204) | Clé Application en lecture sur servers, nodes, allocations, users ; écriture sur servers seulement si actions |
| **Pelican** | Clé Application, même schéma (fork de Pterodactyl) | Mêmes routes `/api/application/servers`, `/servers/external/{id}`, `/nodes`, `/nodes/{id}/allocations`, `/users` (vérifié dans le code source) ; doc intégrée sur `/docs/api` | `POST /api/application/servers/{id}/suspend` et `/unsuspend`, identiques | Clé Application, mêmes droits que Pterodactyl |
| **ClientXCMS** | `Authorization: Bearer <token>`, permissions par « ability » | `GET /api/application/customers`, `GET /api/application/services` (filtres `filter[status]`, `filter[customer_id]`, `include=customer,metadata`, `per_page` ≤ 100, réponse paginée avec total), `/services/{id}` ; Swagger sur `/api/documentation` | `POST /api/application/services/{id}/suspend` et `/unsuspend` | Abilities `customers:index`, `services:index`, `services:show` ; `services:suspend`, `services:unsuspend` si actions |
| **WHMCS** | Identifiant + secret API, rattachés à un rôle API | `GetClients`, `GetClientsProducts` (`status`, `nextduedate`, `serverid`, `dedicatedip`, `assignedips`, pagination `limitstart`/`limitnum`) | `ModuleSuspend`, `ModuleUnsuspend` | Rôle API limité à ces actions, restriction IP |
| **Proxmox VE** | `Authorization: PVEAPIToken=user@realm!tokenid=secret` | `GET /api2/json/cluster/resources` (nœuds, VM, conteneurs) | Hors v1 | Jeton avec séparation des privilèges, rôle `PVEAuditor` |
| **Cloudflare** | Jeton API | Zones, enregistrements DNS (A, AAAA, CNAME, SRV), tunnels et leurs routes ; comptes déduits des zones | Destination d'un enregistrement A, AAAA ou SRV, après un transfert (D87) | `Zone > Zone > Read`, `Zone > DNS > Read`, `Account > Cloudflare Tunnel > Read` |
| **IPAM** | — | Les IP viennent des allocations des panels, de la facturation et du DNS ; plages et réservations se saisissent dans la console | Fait (console) | Adaptateur vers un outil IPAM externe : plus tard |
| **nftables** | Accès au nœud | Règles du pare-feu | Reporté après la v1 | — |

Aucun code de WHMCS n'est repris : l'adaptateur n'utilise que l'API HTTP publique documentée.

## 3. Modèle de données

Tous les objets portent leur **origine** : quel système et quelle instance les a fournis, avec l'identifiant natif. Cairn ne crée jamais d'identifiant à la place d'un système.

```go
type SourceRef struct {
    System   string // "pterodactyl", "clientxcms", "whmcs", ...
    Instance string // nom de l'instance dans la configuration, ex. "ptero-eu"
    ID       string // identifiant natif dans ce système
}

type Customer struct {
    Ref   SourceRef
    Email string // clé de rapprochement principale entre systèmes
    Name  string
}

type ServiceStatus string // "active", "suspended", "expired", "cancelled", "pending"

type Service struct { // côté facturation
    Ref        SourceRef
    CustomerID string
    Product    string
    Status     ServiceStatus
    DueDate    time.Time
    ServerHint string   // identifiant du serveur lié, si la facturation le connaît
    IPs        []netip.Addr
}

type Server struct { // côté panel ou hyperviseur
    Ref        SourceRef
    ExternalID string // ex. external_id de Pterodactyl
    OwnerEmail string
    NodeID     string
    Suspended  bool
    IPs        []netip.Addr
}

type Node struct {
    Ref  SourceRef
    Name string
    FQDN string
    IPs  []netip.Addr
}

type IPRecord struct { // DNS en v1, IPAM plus tard
    Ref      SourceRef
    Addr     netip.Addr
    Assigned bool
    Label    string
}

type Link struct { // rapprochement établi par Cairn
    Service SourceRef
    Server  SourceRef
    Method  string // "mapping", "external_id", "server_hint", "email+name"
}

type Inventory struct {
    CollectedAt time.Time
    Customers   []Customer
    Services    []Service
    Servers     []Server
    Nodes       []Node
    IPs         []IPRecord
    Links       []Link
    Errors      []CollectError // une source en échec n'arrête pas les autres
}
```

**Rapprochement service ↔ serveur**, dans cet ordre, la première règle qui répond gagne :

1. Fichier de correspondance manuel (`mapping.json`), pour les cas que rien d'autre ne résout.
2. `external_id` du serveur égal à l'identifiant du service. C'est le cas normal avec ClientXCMS : son module Pterodactyl écrit `external_id = id du service` à la création et à l'import du serveur (vérifié dans le code de `ClientXCMS/module-pterodactyl`).
3. `ServerHint` fourni par la facturation. Pour ClientXCMS : le champ `data.server_id` du service (identifiant du serveur Pterodactyl), avec `type = "pterodactyl"` et `server_id` du service qui désigne l'instance de panel. Sert de contrôle croisé avec la règle 2 : si les deux ne donnent pas le même serveur, c'est un écart.
4. Même client (email) et même nom : proposé comme lien **probable**, jamais utilisé pour une action.

Chaque lien garde sa méthode, pour que le rapport et les actions sachent à quel point s'y fier.

## 4. Interface commune des adaptateurs

Un adaptateur par système, dans son propre paquet. Les capacités sont séparées : un adaptateur en lecture seule n'a même pas de méthode d'écriture.

```go
type Kind string // "billing", "panel", "hypervisor", "network"

type Collector interface {
    Name() string     // nom de l'instance
    Kind() Kind
    Collect(ctx context.Context) (*Partial, error) // ne remplit que ce que le système connaît
}

type Suspender interface {
    Suspend(ctx context.Context, id string) error
    Unsuspend(ctx context.Context, id string) error
}
```

Règles communes :

- Client HTTP de la bibliothèque standard, avec délai d'expiration, pagination gérée dans l'adaptateur et nombre de tentatives limité sur les erreurs 429 et 5xx.
- Les erreurs d'une source sont rangées dans `Inventory.Errors` ; le rapport indique alors que la comparaison est incomplète au lieu d'inventer des écarts.
- Aucune écriture dans `Collect`. Les tests le vérifient : le faux serveur refuse toute méthode autre que GET (ou l'action de lecture pour WHMCS).

## 5. Flux

### 5.1 Inventaire (`cairn inventory`)

1. Lire la configuration et vérifier que chaque secret attendu est présent.
2. Lancer `Collect` sur toutes les sources en parallèle, avec un délai global.
3. Fusionner les résultats, puis appliquer les règles de rapprochement.
4. Afficher d'abord le résumé chiffré (5.1 bis), puis le détail en tableau, ou tout en JSON avec `--json`. Avec `--save`, l'inventaire est enregistré dans le stockage (section 7) pour comparer dans le temps.

### 5.1 bis Résumé chiffré (`cairn stats`, et en tête de `cairn inventory`)

Pour chaque source, Cairn affiche les compteurs suivants :

| Source | Compteurs |
|---|---|
| ClientXCMS / WHMCS | clients ; services par statut (actif, suspendu, expiré, en attente, annulé) ; services arrivant à échéance sous 7 jours |
| Pterodactyl / Pelican | serveurs (total, suspendus) ; nœuds ; allocations (utilisées, libres) |
| Proxmox | nœuds ; VM et conteneurs (en marche, arrêtés) |
| Cloudflare | zones ; enregistrements DNS ; tunnels (actifs, inactifs) |
| Cairn | liens sûrs, liens probables, écarts par gravité |

Exemple de sortie :

```
ClientXCMS (main)    clients 412   services 538 (actifs 471, suspendus 39, expirés 21, en attente 7)
Pterodactyl (eu)     serveurs 503 (suspendus 41)   nœuds 6   allocations 1 210 / 1 800
Liens                sûrs 488   probables 9
Écarts               haute 3   moyenne 14   basse 5
```

Pour ClientXCMS, les totaux se lisent sans tout télécharger : une requête `GET /services?filter[status]=active&per_page=1` suffit, le total est dans la pagination de la réponse. `cairn stats` reste donc rapide même avec beaucoup de clients. Pour WHMCS, `totalresults` joue le même rôle.

Chaque résumé enregistré avec `--save` permet de suivre l'évolution dans le temps (nouveaux clients, services suspendus, etc.).

### 5.2 Rapport d'écarts (`cairn drift`)

Part de l'inventaire et applique des règles simples, chacune avec un code stable :

| Code | Écart | Gravité |
|---|---|---|
| `D01` | Service actif en facturation, serveur suspendu dans le panel | haute |
| `D02` | Service suspendu ou expiré en facturation, serveur actif | haute |
| `D03` | Serveur sans service lié | moyenne |
| `D04` | Service actif sans serveur lié | moyenne |
| `D05` | IP attribuée au service en facturation mais absente des allocations du serveur lié | moyenne |
| `D06` | Allocation d'un nœud utilisée par un serveur sans service lié (non codée : D03 signale déjà ces serveurs) | basse |
| `D07` | Enregistrement DNS qui pointe vers une IP de tes plages de serveurs (même /24 ou /64 qu'une allocation) qu'aucun serveur n'utilise. Les enregistrements hors de ces plages (site web, mail) ne sont pas jugés | basse |
| `D08` | Lien seulement « probable » (règle 4) | info |
| `D10` | Nœud de panel (Wings) hébergé sur une VM ou un conteneur Proxmox arrêté. Correspondance par nom : nom de la VM = nom du nœud ou premier label de son FQDN | haute |
| `D09` | `external_id` du serveur et `data.server_id` du service désignent des serveurs différents | haute |
| `D11` | VM, conteneur ou serveur suivi sans bonne sauvegarde plus récente que `max_age` (voir BACKUPS.md) | moyenne |
| `D12` | Dernière sauvegarde d'une VM, d'un conteneur ou d'un serveur en échec, ou vérification PBS en échec | haute |
| `D13` | Source de sauvegarde sans sauvegarde réussie plus récente que son `max_age` | moyenne |
| `D14` | Deux serveurs sur la même adresse et le même port, ou deux clients différents sur la même adresse, dans une plage inscrite dans la console | haute |
| `D15` | Adresse réservée, utilisée par autre chose que le client ou la machine prévus | moyenne |
| `D16` | Disque d'un hôte Proxmox qui s'annonce en panne (SMART) | haute |
| `D17` | SSD d'un hôte Proxmox usé à 90 % ou plus | moyenne |

Une règle dont une source a échoué est marquée « non évaluée ». Sortie en tableau ou en JSON, et code de sortie non nul s'il existe un écart de gravité haute (utile en tâche planifiée).

### 5.3 Actions synchronisées (`cairn suspend` / `cairn unsuspend`)

1. **Plan** : Cairn calcule ce qu'il ferait (quel système, quel identifiant) et l'affiche. Seuls les liens sûrs (règles 1 à 3) sont acceptés.
2. **Confirmation** : l'opérateur retape l'identifiant du service. `--yes` n'existe pas en v1.
3. **Exécution** : Cairn agit d'abord sur la facturation, qui propage normalement vers le panel via son module. Il relit ensuite le panel ; si l'état n'a pas suivi, il propose (nouvelle confirmation) d'agir directement sur le panel.
4. **Journal** : une entrée avant l'action (intention) et une après (résultat), voir section 6.

**Redémarrage** (console, droit `infra:write`) : lecture du serveur et de son état sur le panel, identifiant à retaper, intention au journal, `POST /api/client/servers/{uuid}/power` (`restart`) envoyé une seule fois, puis lecture de `/resources` pendant 45 s au plus. Le panel répond avant l'arrêt du serveur et garde l'état jusqu'à 20 s : seul un processus plus récent (durée de marche plus courte) prouve le redémarrage (`done`). Sinon le résultat est `unknown`, jamais `done`. Un serveur suspendu est refusé. La clé client est facultative (`client_token_env`, ou scellée dans la console) ; le test de connexion l'essaie sur `GET /api/client/account`, sans toucher à un serveur.

### 5.4 Tâches planifiées (`cairn tasks`, `cairn web -tasks`)

Fichier `tasks.json` (modèle `tasks.example.json`, ignoré par git), séparé de `cairn.json`. Une tâche absente ou `"disabled": true` ne tourne pas. Plannings : `every 15m` (au moins 1 min), `daily 06:00`, `weekly mon 07:00`, à l'heure de `time_zone` (heure d'été comprise).

| Tâche | Effet |
|---|---|
| `inventory` | relit les sources et enregistre l'inventaire (faite toutes les 15 minutes par `cairn web`, sauf autre réglage) |
| `finance_sync` | importe les factures payées dans le livre des recettes, sans doublon |
| `self_backup` | copie chiffrée de Cairn lui-même, relue, puis suppression des plus anciennes (voir RESTORE.md) |
| `restore_test` | sauvegarde de Cairn, restaurée à côté des vraies données, relue, puis effacée (voir RESTORE.md) |
| `dues_reminder` | échéances à payer et clients en retard, écrits dans `reports_dir` ; rappel (`due`) à 7, 3, 1 et 0 jours, puis chaque semaine de retard |
| `expiry` | dates de fin des domaines et des certificats (5.6), sur le dernier inventaire enregistré ; faite chaque jour à 07:30 par `cairn web`, sauf autre réglage |
| `drift_report` | inventaire puis rapport d'écarts, écrit dans `reports_dir` |
| `weekly_report` | sources, écarts, recettes de la semaine et du mois, bilan du journal d'audit sur 7 jours |
| `overdue` | suspension des impayés (5.5) |

- Une tâche à la fois, sous le même verrou que les actions de la console (sauf `expiry`, qui ne touche pas aux sources et ne bloque donc aucune action) : une tâche et une action ne touchent jamais les sources en même temps. Un passage manqué (machine en veille) est fait une fois, pas rattrapé.
- Chaque passage est au journal : `actor` = `cairn:tasks`, `action` = `task.<nom>`, `step` = `done` ou `failed`, résumé en `detail`.
- Les rapports sont des fichiers `<tâche>-<date>.txt` et `.json` (droits 0600 : ils nomment des clients). Ils passent par une interface `Publisher`, avec le drapeau `Alert` posé quand un humain doit regarder.
- Alertes (D9) : une tâche en échec, et un passage `overdue` arrêté par le disjoncteur ou resté en « facturation seule », partent en événement `action`. Chaque inventaire enregistré par une tâche passe par le même `Monitor` que la console. `cairn tasks run` n'envoie que les échecs, faute de mémoire d'un passage à l'autre.
- Un seul processus doit faire tourner les tâches (`cairn web -tasks` ou `cairn tasks serve`), sinon elles passent deux fois.

### 5.5 Suspension des impayés (tâche `overdue`, paquet `internal/overdue`)

Candidat : service `active`, avec une échéance, d'une source de facturation lue sans erreur, dont l'échéance est dépassée d'au moins `grace_days` jours. Les plus anciens passent en premier.

- **Simulation par défaut** (`"mode": "simulation"`) : le rapport dit ce qui serait fait, rien n'est écrit nulle part. Seul `"mode": "apply"` agit ; aucun champ JSON `apply` n'existe. `cairn tasks run -name overdue -simulate` force la simulation.
- **Plafond** : au plus `max_per_run` suspensions par passage (5 par défaut, 50 au plus) ; le reste est reporté au passage suivant. Un service sans lien sûr est ignoré et n'use pas le plafond.
- **Disjoncteur** : au-delà de `abort_above` candidats (20 par défaut), rien n'est fait : c'est en général une erreur de facturation ou d'import.
- **Exclusions** : `exclude_services`, `exclude_customers` (e-mail), `exclude_products`, `sources`, et `max_days_overdue` pour écarter les échéances trop anciennes (produits à vie, dates non tenues).
- **Même chemin que 5.3** : plan sur lien sûr, facturation d'abord, relecture, journal avant et après chaque écriture (`actor` = `cairn:overdue`). La règle tient lieu de première confirmation. L'action directe sur le panel (seconde confirmation) n'a lieu que si `panel_fallback` est vrai ; sinon le service est noté « facturation seule » et apparaît en D02.
- Un passage qui agit écrit `overdue.run` au journal (intention, puis résumé) et s'arrête au premier échec. Si le journal est injoignable, rien n'est fait.
- La réactivation après paiement reste du ressort de la facturation (ClientXCMS, WHMCS réactivent le service payé) ; Cairn ne réactive rien tout seul.

### 5.6 Expirations (tâche `expiry`, paquet `internal/expiry`)

Page `/reseau/expirations`, réglages avec les tâches. Cairn suit les zones DNS, les noms du DNS qui peuvent répondre en HTTPS, les nodes de panel en `https` (sur le port de Wings), et ce qu'un administrateur écrit. `ignore` écarte des noms (`*.exemple.fr` pour tout ce qui est dessous).

- **Domaines** : RDAP, d'après la liste des registres de l'IANA (relue une fois par jour au plus). Beaucoup d'extensions de pays (`.eu`, `.io`, `.gg`…) n'y sont pas : la date reste « inconnue » et peut être saisie (`exemple.gg 2027-03-01`). La date du registre passe avant la date saisie.
- **Certificats** : connexion TLS sans vérification de la chaîne (un certificat expiré doit être lisible) et sans aucune donnée envoyée. Derrière Cloudflare, c'est le certificat de Cloudflare qui est vu, et la page le dit. Un certificat de courte durée n'alerte que dans le dernier quart de sa vie.
- **Aucune date devinée** : un échec garde la dernière date lue, marquée « ancienne lecture », avec la raison. Un nom du DNS qui n'a jamais présenté de certificat n'est pas une anomalie. S'il en présentait un et ne répond plus pendant sept passages, sa date est oubliée.
- **Faux renouvellement** : le registre de `.com` avance la date d'un an le dernier jour, avant tout paiement (`auto renew period`). Cairn ne l'annonce pas comme un renouvellement. `redemption period` et `pending delete` comptent comme expirés.
- **Adresses contactées** : un nom venu du DNS, d'un panel ou d'un registre n'est contacté que sur Internet (`httpx.PublicDialer`, contrôle après résolution DNS, sans proxy). Un nom écrit par un administrateur peut être sur le réseau local (`httpx.Dialer`). Refus, silence et réponse qui n'est pas du TLS donnent la même raison.
- **Rythme** : une question à la fois aux registres, une seconde entre deux, au plus une par domaine toutes les 20 h, une par semaine quand la fin est loin ; un registre qui répond 429 ou 503 est laissé tranquille le temps qu'il demande. 100 domaines et 500 certificats au plus par passage, 8 minutes au plus, le reste passe le lendemain. Un nom sans HTTPS est réessayé chaque semaine.
- Les rappels envoyés sont notés avec chaque date (collection `expiries`) : un redémarrage ne renvoie rien, et un message refusé par tous les canaux repart au passage suivant.

## 6. Journal d'audit

Collection `audit` dans le stockage (section 7), en ajout seul : le code n'expose aucune méthode de modification ni de suppression. Un document par événement :

```json
{"time":"2026-12-13T18:00:00+01:00","actor":"admin","action":"suspend","target":"clientxcms:main:1234","step":"intent","result":"","detail":""}
```

Champs : `time`, `actor` (utilisateur système ou `--actor`), `action`, `target` (SourceRef), `step` (`intent`, `done`, `failed`, `unknown`), `op_id` (commun aux événements d'une opération), `detail`. Aucun secret ni corps de réponse complet n'y est écrit.

`unknown` veut dire que le résultat n'est pas connu : la source n'a pas répondu et n'a pas pu être relue, ou Cairn a été coupé avant d'écrire le résultat. Dans ce second cas, l'événement est ajouté au démarrage suivant de `cairn web` ou `cairn tasks serve`, avec une alerte. Cairn ne relance jamais l'action de lui-même.

## 7. Stockage

MongoDB, derrière une interface pour ne pas lier le noyau à la base :

```go
type Store interface {
    SaveInventory(ctx context.Context, inv *Inventory) error
    LatestInventory(ctx context.Context) (*Inventory, error)
    AppendAudit(ctx context.Context, e AuditEvent) error
    ListAudit(ctx context.Context, f AuditFilter) ([]AuditEvent, error)
}
```

- Collections : `inventories` (un document par collecte, avec une durée de rétention configurable par index TTL), `drifts` (résultats des rapports), `audit`.
- `growth_marks` : un document par mois et par source de facturation (identifiants et dates seulement), gardé sans limite de durée.
- Un inventaire de plus de 8 Mo est enregistré compressé (`gz` au lieu de `json`) : MongoDB refuse les documents de plus de 16 Mo.
- `meta` : version du schéma. Les migrations (`internal/store/mongostore/schema.go`) s'exécutent à l'ouverture, dans l'ordre, chacune pouvant être rejouée sans risque. Un Cairn plus ancien que la base refuse de l'ouvrir, sauf les versions d'avant ce numéro (jusqu'à la 4132d8d) : elles ne le lisent pas et ouvrent la base sans avertir.
- Pilote officiel `go.mongodb.org/mongo-driver/v2` : isolé dans `internal/store/mongo`.
- Utilisateur MongoDB dédié avec le rôle `readWrite` sur la seule base `cairn`.
- Une implémentation en mémoire (`internal/store/memory`) sert aux tests, pour qu'aucun test n'ait besoin d'une vraie base.

## 8. Configuration et secrets

- Fichier `cairn.json` (lu par la bibliothèque standard), ignoré par git ; un `cairn.example.json` est versionné.
- Le fichier contient les instances et leurs URL, mais **jamais les secrets** : il désigne le nom de la variable d'environnement à lire.

```json
{
  "sources": [
    {"name": "ptero-eu", "type": "pterodactyl", "url": "https://panel.example.com", "token_env": "CAIRN_PTERO_EU_TOKEN"},
    {"name": "main", "type": "clientxcms", "url": "https://billing.example.com", "token_env": "CAIRN_CXCMS_TOKEN"}
  ],
  "store": {"type": "mongo", "uri_env": "CAIRN_MONGO_URI", "database": "cairn"}
}
```

- Exception : les jetons des comptes Cloudflare liés dans la console sont en base, chiffrés (décision D13). La clé reste hors de la base : `cairn.key` à côté de `cairn.json` (`key_file` pour un autre chemin) ou `CAIRN_SECRET_KEY`. Les réglages secrets des extensions suivent la même règle (décision D17).
- Au démarrage, Cairn refuse une URL en `http://` hors `localhost`.

## 9. Tests

- **Tests de contrat** par adaptateur : réponses réelles anonymisées dans `testdata/<système>/<version>/`, servies par `net/http/httptest`. On vérifie l'URL appelée, les en-têtes, la pagination, la conversion vers le modèle, et l'absence d'écriture pendant `Collect`.
- **Tests du noyau** : rapprochement et règles d'écarts sur des inventaires construits à la main.
- Aucun test ne dépend d'un serveur réel. Un mode `cairn check` facultatif vérifie à la main qu'une vraie instance répond comme les fixtures.

## 10. Structure du dépôt

```
cmd/cairn/            point d'entrée et sous-commandes
internal/core/        modèle, fusion, rapprochement
internal/drift/       règles d'écarts
internal/action/      plan, confirmation, exécution
internal/overdue/     suspension des impayés (simulation, plafond, disjoncteur)
internal/tasks/       plannings, tâches planifiées, rapports
internal/alert/       alertes Discord, Telegram, e-mail, webhook
internal/totp/        codes à usage unique (double authentification)
internal/qr/          QR code en SVG pour l'application d'authentification
internal/secret/      chiffrement des jetons saisis dans la console
internal/tenant/      clients : accès, invitations, jetons, et ce que chacun peut voir
internal/portal/      espace client et API client (cairn portal), à part de la console
internal/oidc/        connexion par un fournisseur OpenID Connect (clients et équipe)
internal/webkit/      aides HTTP communes à la console et à l'espace client
internal/icons/       icônes communes
internal/selfbackup/  sauvegarde et restauration de Cairn lui-même
internal/settings/    réglages de la console par-dessus les fichiers
internal/cflink/      comptes Cloudflare liés dans la console
internal/audit/       journal d'audit
internal/store/       interface Store, mongo/ et memory/
internal/status/      page de statut, annonces, disponibilité, dossiers d'incident
internal/sla/         disponibilité promise, comparée aux mesures
internal/brand/       nom, couleur et logos
internal/distribution/ distribution personnalisée : lecture, extensions livrées, création
internal/automate/    automatisations : règles, essai sans effet, envoi, historique
internal/extension/   extensions : manifeste, installation, isolation, événements
sdk/                  kit pour écrire une extension en Go, et son protocole
examples/             extensions d'exemple
internal/config/      lecture de cairn.json et des variables d'environnement
adapters/pterodactyl/ premier adaptateur, réutilisé pour Pelican
adapters/...          un dossier par système
testdata/             fixtures des tests de contrat
docs/                 DESIGN.md, FINANCE.md, BACKUPS.md, STATUS.md, SLA.md, PORTAL.md, EXTENSIONS.md...
```

## 11. Décisions d'architecture

- **D1. Interface** : CLI (`cairn`), console web (`cairn web`, paquet `internal/web`, rendu côté serveur `html/template`, un seul script, `static/suggest.js`, pour les suggestions de recherche des comptes connectés, CSP `default-src 'none'`, écoute locale par défaut, TLS et compte requis pour écouter sur le réseau) et API JSON sous `/api/v1` (jetons avec empreinte SHA-256 en base, limite de débit, OpenAPI généré depuis la table des routes). Comptes (`cairn user`, PBKDF2-SHA256 600 000 itérations, désactivés jamais supprimés) avec rôles `billing`, `infra`, `network`, `admin` ; console découpée en espaces `/facturation`, `/infra`, `/reseau`, `/systeme`. Sessions en mémoire (cookie HttpOnly SameSite=Strict, 2 h d'inactivité, 12 h max), formulaires avec jeton CSRF et contrôle d'origine. Double authentification TOTP facultative par compte (RFC 6238, SHA-1, 6 chiffres, 30 s, ±1 pas ; QR code dessiné par `internal/qr`, sans dépendance ; dix codes de secours gardés en empreinte SHA-256 ; dernier pas accepté gardé en base pour refuser le rejeu ; `-require-2fa` pour l'imposer). Le secret TOTP est stocké en clair dans MongoDB, protégé comme la base elle-même. Actions confirmées et journalisées, une seule action sur les sources à la fois. Sans compte, la console reste en lecture seule et locale. Rien n'est écrit chez Cloudflare.
- **D2. Stockage** : MongoDB, derrière l'interface `Store` (section 7).
- **D3. IPAM** : les règles d'IP s'appuient sur les panels, la facturation et le DNS ; un adaptateur IPAM pourra être ajouté ultérieurement.
- **D4. nftables** : prévu dans une version ultérieure.
- **D5. Lien service ↔ serveur** : passe par l'extension de la facturation. Pour ClientXCMS, le module Pterodactyl pose `external_id = id du service` sur le serveur et garde `data.server_id` dans le service. Aucune extension Cairn n'est nécessaire.
- **D6. Pelican** : ses routes Application sont identiques à celles de Pterodactyl. Un seul adaptateur `pterodactyl` gère les deux, avec `"type": "pelican"` et des fixtures séparées dans `testdata/pelican/`.
- **D7. Pagination ClientXCMS** : l'API utilise la pagination standard de Laravel (`data`, `links`, `meta.total`, `meta.last_page`).
- **D8. Sauvegardes** (14/12/2026, à la demande de Keny) : Cairn liste les sauvegardes sans jamais en créer, restaurer ni supprimer. Une source par stockage (`proxmox-backups`, `pbs`, `pterodactyl-backups`, `pelican-backups`, `s3`, `gdrive`, `dir`), de genre `backup`, avec le modèle commun `core.Backup`. Le rattachement passe par un indice (VMID, UUID du serveur, ou nom vzdump / chemin Wings reconnu) résolu par `core.LinkBackups`, seulement s'il est unique. Signature S3 v4 et JWT Google écrits avec la bibliothèque standard ; SFTP passe par un montage (`dir`) pour éviter une dépendance. Règles D11 à D13. Détails : BACKUPS.md.
- **D10. Pannes et arrêts** (24/12/2026) : une panne reste dans sa source ou sa tâche (panic compris) et n'arrête pas Cairn. La collecte garde une part du délai pour enregistrer ce qui a été lu. Une écriture envoyée est suivie jusqu'à son résultat, même pendant un arrêt : sans réponse claire, l'état est relu sur la source. À l'arrêt (Ctrl-C, SIGTERM), l'action en cours a 10 s pour finir normalement, puis s'arrête à son étape suivante, 60 s au plus en tout.
- **D11. Redirections** (24/12/2026) : les identifiants ne suivent jamais une redirection vers une autre adresse, et une écriture n'en suit aucune. Une source qui redirige est signalée en erreur avec l'adresse à corriger.
- **D9. Alertes** : paquet `internal/alert`, canaux Discord (webhook), Telegram (Bot API), e-mail (SMTP avec TLS ou STARTTLS) et webhook JSON, déclarés dans la section `alerts` de `cairn.json`, secrets en variables d'environnement. Un `Monitor` compare chaque inventaire enregistré au précédent : sources en erreur et écarts de gravité haute sont envoyés quand ils apparaissent, rappelés après `repeat`, et signalés quand ils disparaissent. Les actions échouées (suspension, import, actualisation) sont toujours envoyées. Les problèmes en cours sont gardés dans la base (`alerts_open`) : un redémarrage ne les renvoie pas, et annonce la fin de ceux qui ont cessé pendant l'arrêt.
- **D12. Page de statut** (24/12/2026) : `/statut`, servie hors de la console, privée par défaut. Les états viennent de l'inventaire enregistré (aucune sonde) et des incidents déclarés ; dans le doute, « non mesuré ». `cairn web` les note chaque minute sous forme de périodes (`status_periods`). Le modèle est dans `internal/status` ; la page publique passe par un type à part (`publicPage`) qui ne porte ni mesure, ni identifiant, ni auteur. Détails : STATUS.md.
- **D13. Réseau** (24/12/2026) : `core.ResolveHosts` part des enregistrements DNS et des routes de tunnel et cherche le service derrière chaque nom, dans cet ordre : choix manuel, nom du node, domaine ou nom du service, adresse et port, adresse seule, premier mot du nom. Un lien par l'adresse d'un node ou par le premier mot du nom est « à confirmer » ; si plusieurs serveurs conviennent, Cairn les liste sans choisir. Les comptes liés dans la console (`cloudflare_accounts`) s'ajoutent aux sources de `cairn.json` pour toute commande qui enregistre l'inventaire ; un compte illisible devient une source en erreur. Jeton chiffré en AES-256-GCM, lié au nom du compte. Liens manuels dans `host_links`.
- **D14. Réglages dans la console** (24/12/2026) : sources, tâches, alertes et finances se règlent sur `/systeme/reglages` (permission `settings`, administrateurs seulement). Le paquet `internal/settings` superpose la base (`settings`) aux fichiers : la console gagne, clé par clé, les fichiers ne sont jamais écrits. Un changement remplace les adaptateurs, les canaux et les tâches sans redémarrage ; `cairn web` a toujours un planificateur, et `task_runs` garde le dernier passage pour rattraper une fois une tâche manquée (jamais la suspension des impayés). Secrets en AES-256-GCM, liés à la clé du réglage, jamais renvoyés au navigateur ; changer d'hôte ou de port oblige à les retaper. Contre les requêtes détournées : `httpx.Dialer` refuse, après résolution DNS, les adresses de lien local, de métadonnées et de multidiffusion ; les adresses privées restent permises, car les panels y vivent ; tests limités par compte et journalisés, réponses jamais affichées, refus et silence rendus par la même phrase. Aucun chemin de fichier libre ne vient de la console : `ca_file` et le chemin d'une clé Google restent dans `cairn.json`, et un dossier `dir` se choisit parmi ceux que la machine autorise (`CAIRN_BACKUP_DIRS`). Chaque réglage porte une version : un formulaire périmé est refusé.
- **D15. Saisie à la main** (24/12/2026) : clients, services et machines peuvent être saisis dans la console, sans système branché. Ils vivent dans la collection `settings` (`manual:customer:`, `manual:machine:`, `manual:service:`), jamais dans les données d'un système, avec des références `manual:saisie:<id>` et un type de source propre : aucune règle d'écart ni suspension ne les prend pour des données de facturation. Ils sont ajoutés à l'inventaire à la lecture (`core.WithManual`, sans effet s'il est refait). Clients et services demandent `customers:write`, machines `infra:write` ; le coût n'est lu et modifié qu'avec `finance:write`, et compte dans la rentabilité. Une fiche encore utilisée ne se retire pas. Aucun mot de passe ni clé SSH n'est enregistré. Un lien service ↔ serveur fait dans la console (`link:<service>`) passe avant `mapping.json`.
- **D16. Espace client** (24/12/2026) : un processus à part (`cairn portal`, paquet `internal/portal`) sert les clients, pour que la console ne soit jamais publique. Il n'importe ni `internal/web`, ni `internal/action`, ni un adaptateur (un test le vérifie), ne lit que la section `store`, et se contente d'un compte MongoDB réduit (`deploy/mongo-portal.js`). L'isolation est dans `internal/tenant` : tout passe par `Index.View`, qui ne prépare que ce qui appartient au client, d'après le numéro de client de la facturation (`Service.CustomerID`) ; l'accès est relu en base à chaque requête. Les noms rattachés par le nom du service, les liens probables et les adresses privées en sont exclus. Comptes, accès, invitations et jetons sont à part de ceux de la console. Connexion externe : OpenID Connect, code avec PKCE et jeton d'identité vérifié, sans dépendance ; une adresse identique ne lie jamais un compte existant ; secrets scellés avec une clé à part (`portal.key`). Ce que Cairn ne mesure pas (charge, attaques) est annoncé comme tel. Détails : [PORTAL.md](PORTAL.md).
- **D17. Extensions** (24/12/2026) : une extension est un programme à part, lancé et surveillé par `cairn web`, qui échange des lignes JSON-RPC 2.0 sur son entrée et sa sortie standard (`sdk/protocol`, version `v1`). Préféré à HTTP ou gRPC : aucun port à ouvrir, donc le réseau de l'extension peut être fermé en entier, et n'importe quel langage convient sans bibliothèque. Préféré aux greffons Go et à du code chargé dans Cairn : une panne ou une faille y toucherait tout. Isolation par Landlock, seccomp et limites de ressources, dans `internal/extension/sandbox` ; sans elle, Cairn refuse de lancer l'extension, sauf `allow_unconfined`. Permissions en liste fermée et en lecture seule. Ce que veut l'administrateur est écrit en base (`Admin`), et `cairn web` l'applique (`Supervisor`) : console et commandes suivent le même chemin. L'extension décrit ses pages, Cairn les dessine. Détails : EXTENSIONS.md, EXTENSION-SDK.md, EXTENSION-SECURITY.md, EVENTS.md.
- **D18. Tickets de support** (24/12/2026) : un adaptateur qui lit des tickets implémente `core.TicketReader`. Les tickets ne passent pas par l'inventaire, qui est enregistré, comparé et donné aux extensions : la console les lit à la demande et les garde une minute en mémoire. Discord est lu avec un bot propre à Cairn, sans dépendre du bot de tickets : un ticket est un salon où quelqu'un a été ajouté nommément, ou un fil. Le client vient du système ou d'un choix fait à la main (`ticket-link:` dans `settings`), jamais d'un nom ressemblant. Seul un ticket de la liste peut être ouvert, pour que l'adresse de la page ne serve pas à lire un autre salon. Lecture seule. Détails : [TICKETS.md](TICKETS.md).
- **D19. Expirations** (24/12/2026) : RDAP plutôt que WHOIS, dont chaque registre a son propre format de texte : le lire reviendrait à deviner. Sans RDAP, la date est saisie à la main. Tâche active par défaut quand rien n'est réglé, car elle ne fait que lire ; elle fait connaître les noms de domaine à leur registre, et rien d'autre. Détails : section 5.6.
- **D20. Distribution personnalisée** (24/12/2026) : un hébergeur fait sa version de Cairn avec un dossier (`distribution.json`, images, archives d'extensions), désigné par `CAIRN_DISTRIBUTION`, et non en modifiant ou en recompilant le code : il garde ainsi les mises à jour. Le paquet `internal/distribution` le lit strictement ; un dossier faux ou prévu pour une autre version arrête le démarrage, car une demi-distribution serait plus dure à comprendre. Ordre : console, fichiers et options, distribution, Cairn. Elle ne décide jamais à la place de l'administrateur : ses extensions restent éteintes jusqu'à leur approbation, et elle ne peut ni suspendre un client d'office, ni contenir une source ou un secret. L'apparence (`internal/brand`) se règle aussi seule dans la console ; elle est rangée dans `portal_settings`, que le compte MongoDB réduit de l'espace client lit déjà. Une seule couleur est demandée, et Cairn en tire des teintes au contraste suffisant. Un logo est servi avec une CSP qui interdit tout script. Détails : [DISTRIBUTION.md](DISTRIBUTION.md).
- **D21. Connexion externe de l'équipe** (24/12/2026) : un fournisseur OpenID Connect peut remplacer le mot de passe d'un compte de la console, jamais décider qui entre. L'identité (`issuer` et `sub`) est liée depuis Mon compte, mot de passe à l'appui ; ni compte créé à la volée, ni rapprochement par adresse e-mail, ni rôle venu du fournisseur. La 2FA de Cairn reste demandée. Le mot de passe ne se désactive pas : une panne du fournisseur ne ferme pas la console. Réglage `signin` de `internal/settings`, secret scellé avec `cairn.key` ; pages dans `internal/web/external.go`. Le cookie de session reste `SameSite=Strict` : le retour affiche une page qui avance seule au lieu de rediriger, et la liaison retrouve sa session par l'état gardé au départ. Retirer un fournisseur ferme les sessions qu'il a ouvertes.
- **D22. Assistant IA en lecture seule** (24/12/2026) : `/assistant` demande à un modèle d'expliquer une panne ou un journal. Éteint sans réglage `assistant` ; service choisi par l'administrateur, modèle local compris, sans fournisseur par défaut. Le modèle ne reçoit aucun outil : sa réponse est un texte affiché, échappé, sans lien. Le texte est masqué (`internal/mask`), montré tel qu'il partira, puis envoyé après confirmation ; un changement de service oblige à relire. Le contexte suit les permissions de la personne. Masquage avant coupure, pour ne jamais laisser une moitié de clé. Demandes en mémoire seulement, une heure ; l'audit ne garde jamais le texte. Un seul essai par demande, car un second serait facturé. HTTP direct plutôt qu'un SDK par fournisseur : deux formats suffisent, sans dépendance. Détails : ASSISTANT.md.
- **D23. Sauvegarde de Cairn** (24/12/2026) : `internal/selfbackup`, à ne pas confondre avec les sauvegardes des clients (D8). Un fichier `.cairnbak` contient toute la base (BSON), les clés de scellement, les fichiers de configuration et les extensions, chiffrés par morceaux en AES-256-GCM. La clé du fichier vient d'un échange X25519 avec une clé publique tirée d'un mot de passe (PBKDF2) : Cairn ne garde que la partie publique, il écrit donc des sauvegardes seul sans pouvoir rouvrir les anciennes. Chaque fichier est relu en entier avant de recevoir son nom. La restauration se fait en ligne de commande, Cairn arrêté : une base en service ne peut pas être remplacée sous la console, et une machine neuve n'a pas encore de compte. Elle charge les collections à côté (`restauration_*`), les compte, puis les renomme ; une marque dans `meta` empêche d'ouvrir une base à moitié remplacée. La suspension réelle des impayés revient en simulation. Pas de `mongodump` : il faudrait l'installer partout, et il ne connaît ni les clés ni les extensions. Détails : RESTORE.md.
- **D24. Automatisations** (24/12/2026) : le paquet `internal/automate` applique des règles écrites dans la console (« quand, à condition que, alors »). Ses déclencheurs sont une liste fermée, préférée à un langage de règles : chacun se lit en une phrase et porte la permission de la page dont il parle. Il écoute le bus d'événements des extensions (`Supervisor.Listen`) et relit chaque minute le dernier inventaire et les dernières mesures ; il n'a ni second bus ni collecte. Il n'importe ni `internal/action` ni un adaptateur : une règle ne fait qu'écrire sur les canaux d'alerte. Une action qui change quelque chose passera par l'accord d'une personne. L'historique sert aussi de file d'envoi. Détails : [AUTOMATIONS.md](AUTOMATIONS.md).
- **D25. Thèmes et pages d'extensions de l'espace client** (24/12/2026) : un thème (`internal/brand/themes.go`) ne change que les surfaces et les coins ; le nom, le logo et la couleur restent ceux de D20, et la couleur est recalculée sur les fonds du thème. La feuille est produite par le serveur, sans script ni style dans la page. Une extension ne montre une page à un client que par `portal:page` : la console lance alors son programme une fois par client, avec ses seules données et sans autre permission que le réseau approuvé, puis enregistre la page (`portal_pages`). Préféré à un filtre sur les pages de la console, car un programme qui connaît tous les clients peut se tromper ou mentir ; et à un appel direct depuis l'espace client, qui aurait relié le processus public à la console. En échange, la page n'est pas calculée à la demande. Elle est réservée au titulaire, car rien ne la limite aux services d'un collaborateur.
- **D26. Croissance** (24/12/2026) : la page compare des relevés mensuels (`growth_marks`, paquet `internal/growth`), car les inventaires sont souvent effacés au bout de 90 jours. Un relevé par mois et par source, remplacé jusqu'à la fin du mois, ne contient ni nom ni adresse e-mail. `cairn web` le tient à jour toutes les 15 minutes et, au démarrage, remplit les mois passés d'après les inventaires encore gardés. Un client compte tant qu'il a un service actif ou suspendu. Dans le doute, rien : une source en panne tout un mois laisse ce mois vide, une source qui vient d'être branchée n'apporte aucun « nouveau » client, une source retirée ne fait partir personne. Le revenu vient du livre des recettes, pas des tarifs : renouvellement si le service a déjà payé ou existait avant le livre, premier paiement sinon, « autres » quand rien ne permet de trancher.
- **D27. Adresses IP** (24/12/2026) : plages et réservations sont saisies dans la console et vivent dans la collection `settings` (`ip:range:<id>`, `ip:reserved:<adresse>`), sans nouvelle collection. L'adresse est la clé de la réservation : la base refuse elle-même d'en donner une deux fois. Elles entrent dans l'inventaire par `core.WithManual`, et `core.AddressBook` en déduit l'état de chaque adresse, pour la page comme pour les règles `D14` et `D15`. Seules les plages inscrites sont jugées : ailleurs, deux sites peuvent employer la même adresse privée, et une mise à jour n'ajoute aucune alerte à une installation existante. Un serveur de panel ne possède que ses ports ; un service sans serveur de panel, ou une machine louée à un client, possède toute l'adresse. Permission `network` ; rien n'est écrit sur un système. Complète D3 : un outil IPAM externe reste possible comme adaptateur.
- **D28. Recherche dans les logs** (24/12/2026) : Cairn interroge un serveur Loki (`adapters/loki`, lecture seule) au moment de la recherche et ne garde aucune ligne. Préféré à une collecte par l'agent de Cairn : stocker et indexer des logs demanderait une seconde base, une rétention et une purge que Loki a déjà, et l'agent resterait limité aux mesures. `internal/logs` porte l'interface `Searcher` : une autre source peut s'ajouter sans toucher à la page. Permission `logs` à part de `infra`, car les logs contiennent des données personnelles ; elle n'est pas un droit de jeton d'API. Masquage par `internal/mask` avant l'affichage. Une recherche qui ne peut pas être inscrite au journal n'est pas affichée ; le texte cherché n'y est jamais écrit. Détails : [LOGS.md](LOGS.md).
- **D29. Console sur `/admin`** (24/12/2026) : la console répond à la racine et sous `/admin`, pour partager un nom avec l'espace client. Les deux restent des processus séparés (D16) ; c'est le proxy qui répartit. Les pages gardent leurs adresses de racine et `internal/web/mount.go` ajoute le préfixe à la sortie (liens, redirections, cookies), pour ne pas l'imposer à chaque gabarit. Ouverte sous `/admin`, la console limite ses cookies à `/admin/` : l'espace client ne les reçoit pas. Contrepartie : même origine pour les deux et console joignable d'internet, à limiter dans le proxy.
- **D30. Prix des offres** (25/12/2026) : Cairn calcule un prix (`internal/finance/pricing.go`) mais ne l'écrit dans aucune facturation : un changement de charge ou d'ACRE ne touche donc jamais un prix en ligne sans qu'une personne le reporte. Le coût d'une machine se partage selon une capacité à vendre saisie à la main, en Go sans préciser mémoire ou disque, et les charges récurrentes selon le coût des machines : la somme des parts redonne toutes les charges. Une offre existante sans type de prix reste « forcée ». Détails : [FINANCE.md](FINANCE.md), section 7.
- **D31. Factures et remboursements** (25/12/2026) : Cairn suit les factures mais n'en émet pas, pour garder une seule numérotation, celle de la facturation. Un remboursement partiel est une recette négative liée à l'originale (`Entry.Refunds`), saisie ou proposée depuis un relevé bancaire, car l'API de ClientXCMS ne donne pas les avoirs. Un remboursement total importé ensuite est réduit de ce qui a déjà été rendu. Détails : [FINANCE.md](FINANCE.md), section 8.
- **D32. Fin des accès et secret de double authentification** (25/12/2026) : dans l'espace client, une session ouverte par un fournisseur externe garde son nom et tombe dès que la liaison est retirée ou que le fournisseur n'est plus proposé, comme dans la console (D21) ; celle qui demande le retrait reste ouverte. Le secret de double authentification d'un compte de la console est chiffré avec `cairn.key` et lié au nom du compte. `cairn web` chiffre à son démarrage ceux qui étaient en clair ; s'il ne peut pas, ils continuent de marcher et le journal le dit. Sans la clé, un code de secours ouvre encore le compte. Pas de nouvelle version de schéma, pour ne pas interdire un retour en arrière : un Cairn plus ancien refuse alors les codes de l'application, et il faut un code de secours ou `cairn user 2fa-off`.
- **D33. Un seul Cairn au travail par base** (25/12/2026) : tâches, extensions, automatisations et mesures sont faites par un seul processus, inscrit dans `meta` (`holder`, `internal/store/mongostore/holder.go`) et renouvelé toutes les 30 secondes, à l'heure du serveur MongoDB. Un second `cairn web` ouvre sa console et attend ; il prend la suite tout de suite après un arrêt normal, deux minutes au plus après une coupure. Préféré à un refus de démarrer, qui empêcherait un redémarrage après une panne. Un processus remplacé pendant que la base ne lui répondait pas s'arrête de lui-même. Un Cairn plus ancien ignore ce verrou.
- **D34. Connexion depuis le site de l'hébergeur** (25/12/2026) : un site de facturation connaît déjà le client mais n'est pas toujours un fournisseur OpenID Connect. `internal/portal/site.go` accepte donc un lien à usage unique, demandé de serveur à serveur avec une clé tirée par Cairn. L'espace client commence toujours la connexion et garde un `state` en cookie : un lien simple, fabriqué par le site seul, permettrait de connecter quelqu'un au compte d'un autre à son insu. Le client est reconnu par son numéro de facturation, qui fait partie de la clé du fournisseur (`Provider.Key`) ; un compte existant avec la même adresse n'est jamais repris. OpenID Connect reste préférable quand le site le propose. Détails : [PORTAL.md](PORTAL.md).
- **D35. Ce que l'espace client lit de l'inventaire** (26/12/2026) : son compte MongoDB ne lit plus `inventories`, mais `portal_index`, un seul document que la base refait à chaque inventaire enregistré et à chaque nom de domaine rattaché ou détaché à la main, ainsi qu'au démarrage de `cairn web`. Il vient de `tenant.NewIndex` : services de chaque client tels qu'ils s'affichent, adresses e-mail réduites à une empreinte qui sert seulement à comparer. Un seul document plutôt qu'un par client : MongoDB ne sait pas donner un droit par document, et la connexion externe doit chercher parmi tous les clients. Un compte MongoDB d'avant ce changement continue de lire les inventaires jusqu'à ce que `deploy/mongo-portal.js` soit relancé. Pas de nouvelle version de schéma, pour ne pas interdire un retour en arrière. Détails : [PORTAL.md](PORTAL.md).
- **D36. Mesures des machines** (26/12/2026) : Cairn garde l'historique de ce que les systèmes branchés mesurent déjà (`core.Meter`, d'abord Proxmox VE), sans rien installer sur les machines ; un agent ne viendra que pour ce qu'aucune API ne donne. `metrics.Recorder` lit toutes les 5 minutes, à part de l'inventaire, dans le seul Cairn au travail (D33). Chaque mesure est gardée 8 jours, puis la moyenne et le pic de chaque heure 400 jours : `metrics_recent` et `metrics_hours`, un document par machine et par jour ou par mois, effacés par MongoDB. Collections ordinaires plutôt que « time series », qui ne se renomment pas : la restauration (D23) en a besoin. Ce que le système ne dit pas reste vide, un compteur qui recule n'invente pas un débit, et un trou reste un trou sur le graphique. Détails : [PERFORMANCES.md](PERFORMANCES.md).
- **D37. Machines à surveiller** (26/12/2026) : `metrics.Watcher` lit les mesures et signale un processeur, une mémoire ou un disque à 90 %, et un disque plein dans 30 jours. Une seule règle sert à la page, à l'API et aux alertes (`capacity`). Fin de l'alerte à 85 % ou 45 jours, pour ne pas la répéter autour du seuil. Le rythme d'un disque est la médiane des pentes entre ses moyennes quotidiennes, que ne fausse ni un nettoyage ni une copie isolée. La mémoire d'une VM est exclue : l'hyperviseur compte le cache de l'invité comme utilisé. Une machine muette n'est ni saturée ni guérie. Les seuils se règlent dans la console (`usage_limits`), pour toutes les machines à la fois ; zéro arrête la surveillance, et la fin d'une alerte se déduit du seuil.
- **D38. Mesures des serveurs de panel** (26/12/2026) : l'API client ne les donne qu'un serveur à la fois et limite les demandes par compte. L'adaptateur les espace, en fait 180 par passage, à tour de rôle au-delà, et laisse un node en panne jusqu'au passage suivant. Sans clé client, rien n'est demandé. Ces serveurs n'envoient pas d'alerte : un client qui utilise tout ce qu'il a acheté n'est pas une panne. Pas de lecture directe de Wings : il faudrait un accès à chaque node.
- **D39. Dépendances et incidents** (26/12/2026) : la carte se calcule à chaque affichage depuis l'inventaire (hôte, VM, node de panel, serveurs), sans rien enregistrer ni deviner : un node est sous sa VM si une seule porte son nom (`core.NodeVM`). Un incident garde les références des machines que la personne a laissées cochées (`Notice.Machines`) ; Cairn propose, il ne déclare jamais seul. Ces références restent dans la console, même quand l'incident est public.
- **D40. Matériel et disques** (26/12/2026) : Proxmox donne le processeur, la mémoire, et la santé et l'usure des disques avec le rôle `PVEAuditor` déjà demandé. Cairn les lit donc par l'API, sans agent, à chaque inventaire : deux appels par hôte allumé, 20 secondes au plus en tout, et un refus n'empêche pas l'inventaire. Un agent ne se justifie plus que pour les températures et les machines sans Proxmox. Le numéro de série reste dans l'inventaire et la page de la machine : ni les anomalies ni les alertes ne le citent.
- **D41. Lien vers le panel** (26/12/2026) : l'adresse publique de chaque panel est un réglage à part, jamais celle de la source, qui peut être interne. La console prépare le lien complet dans `portal_index` : l'espace client ne connaît toujours ni les sources, ni les identifiants internes. Le lien n'ouvre pas de session dans le panel : il faudrait donner à l'espace client un droit sur lui.
- **D42. Sessions des clients** (26/12/2026) : gardées dans MongoDB (`portal_sessions`) sous l'empreinte SHA-256 du cookie, avec une empreinte de l'état du compte à la place du mot de passe haché. Le jeton des formulaires se calcule du cookie et n'est pas enregistré. Si le compte réduit n'a pas encore le droit d'y écrire, les sessions restent en mémoire comme avant. Elles sont exclues des sauvegardes. Celles de la console restent en mémoire.
- **D43. Double authentification des clients** (26/12/2026) : même mécanisme que la console (TOTP, chaque code une seule fois, dix codes de secours en empreinte), au choix du client, et pour le mot de passe seulement : un fournisseur externe a la sienne. Le secret est scellé avec la clé de l'espace client, que lui-même ne crée jamais : une clé née de son côté ne serait pas celle de la console. L'équipe peut la retirer depuis la fiche du client, avec trace dans le journal. L'hébergeur peut l'exiger (`second_factor`) : contrôle à chaque requête dans `member`, fermé si la clé manque plutôt que levé en silence.
- **D44. E-mails aux clients** (26/12/2026) : un serveur d'envoi propre à l'espace client, à part des canaux d'alerte de l'équipe, dont il ne doit pas lire les secrets. L'envoi SMTP est commun (`internal/mailer`). Le lien « mot de passe oublié » n'est pas enregistré : il contient le compte, son état et une heure de fin, scellés ; changer le mot de passe change cet état, donc il ne sert qu'une fois. Il ne connecte pas. Les notifications sont éteintes au départ et notées comme envoyées avant l'envoi : mieux vaut un message perdu que répété.
- **D45. Déconnexion demandée par le fournisseur** (26/12/2026) : OpenID Connect Back-Channel Logout 1.0, pour la console et l'espace client. Le serveur du fournisseur poste un jeton signé ; sa signature remplace le contrôle d'origine et le jeton de formulaire. Cairn garde avec la session l'identifiant (`sid`) reçu à la connexion et ne ferme que celle-là, ou toutes celles de la personne chez ce fournisseur s'il ne nomme pas de session. Un jeton rejoué est accepté : il ne peut que déconnecter à nouveau, pendant quelques minutes. Préféré à la variante par le navigateur (« front-channel »), qui dépend de cookies tiers. Une session ouverte par mot de passe n'est jamais touchée.
- **D46. Actions proposées par une extension** (26/12/2026) : une extension demande (`actions:propose`), une personne agit. Approuver mène à la page habituelle de l'action, avec les droits de cette personne, le plan relu et l'identifiant retapé, plutôt qu'à un bouton « oui » qui lancerait l'action au nom de l'extension : il n'existe donc toujours aucun chemin d'une extension vers un système. Liste fermée de trois actions, celles que Cairn sait déjà faire et vérifier ; l'extension doit pouvoir lire la cible. Une demande vaut pour une action et une cible précises, une fois. Collection `extension_proposals`, effacée après 90 jours ; le journal d'audit garde la suite. Un Cairn plus ancien refuse d'installer une extension qui demande cette permission, et ignore la collection.
- **D47. Budget de jetons de l'assistant** (26/12/2026) : chaque demande est inscrite avant de partir, avec une estimation de ce que le modèle va lire, puis corrigée avec le compte du fournisseur. Une demande en cours ou coupée par un arrêt compte donc aussi, et rien ne part si l'inscription échoue. Budget en jetons et non en euros : les prix changent sans que Cairn le sache. Il porte sur le mois et sur toute l'équipe, et ne réserve pas la réponse, dont la taille est inconnue. Collection `ai_usage`, effacée après 400 jours, sans aucun texte ; un Cairn plus ancien ignore la collection et le budget.
- **D48. Opérations longues** (26/12/2026) : `internal/jobs` fait les travaux longs en arrière-plan, un à la fois, étape par étape ; l'état est dans MongoDB (`jobs`), donc toute console de la base peut suivre, arrêter ou reprendre. Seul le Cairn au travail (D33) les exécute. Le verrou des actions est pris pour une étape, pas pour toute l'opération. Une étape réussie n'est jamais refaite ; les autres le sont à la reprise, demandée par une personne, ou toute seule après un arrêt si ce type d'opération le permet (`AutoResume`, réservé à ce qui ne fait rien en double) et trois coupures au plus. Premier usage : l'import des paiements lancé depuis la console, jusque-là coupé après deux minutes. La sauvegarde de Cairn lancée à la main passe aussi par là, sans prendre le verrou : elle ne touche aucun système relié. La route d'API `POST /api/v1/finance/sync` garde son contrat et attend toujours la fin. Historique de 90 jours.
- **D49. Formulaires et pages des extensions** (26/12/2026) : une extension décrit un formulaire comme le reste de sa page, sans HTML ; Cairn le dessine, porte le jeton CSRF, relit la page pour connaître les champs et ne transmet que des valeurs vérifiées. Permission à part (`ui:form`, sensible) : l'extension reçoit ce que l'équipe écrit. L'envoi demande le droit d'agir sur les domaines qu'elle lit et passe une seule fois, sans nouvel essai. Il ne donne aucun pouvoir sur les systèmes. Pas de champ secret, pas de formulaire pour les clients. `ui.pages` ajoute jusqu'à six entrées de menu.
- **D50. Webhooks entrants et événements entre extensions** (26/12/2026) : l'adresse d'un webhook porte un secret, créé par un administrateur, montré une fois et gardé en empreinte. Cairn attend la réponse de l'extension avant de répondre `204` : le message n'est pas mis en file, donc rien ne se perd si Cairn s'arrête, et c'est l'expéditeur qui renvoie. Entre extensions, un événement ne va qu'à celles qui lisent au moins les mêmes domaines, sinon il contournerait l'approbation ; il n'atteint pas les automatisations.
- **D51. Menu réglable** (26/12/2026) : la console, sinon la distribution, choisit les pages cachées et ajoute des raccourcis. Cacher une page ne change aucun droit, et la page le dit : la sécurité reste dans les rôles, contrôlés par le serveur. Le tableau de bord et la configuration restent toujours, pour pouvoir revenir. Liste des clés dans `internal/settings/menu.go`, comparée au menu par un test.
- **D52. Extension comme source de données** (26/12/2026) : seul `cairn web` lance les extensions, mais plusieurs commandes enregistrent un inventaire. Cairn demande donc la liste à l'extension toutes les 5 min, la vérifie en entier et la garde dans MongoDB (`extension_objects`) ; toute commande lit cette copie, comme une source de plus (système `extension`). Limité aux serveurs et aux machines : clients et services décident de l'espace client et des suspensions, donc restent aux adaptateurs. Aucun lien automatique vers un service, aucune action sur ces serveurs, et une extension en panne ne coupe pas les règles d'écart des panels.
- **D53. Transfert d'un serveur** (26/12/2026) : la copie passe par les sauvegardes du panel et par Cairn, pas de node à node ni en SFTP : cela marche entre deux panels qui ne se connaissent pas, sans nouvelle dépendance, et la source est seulement lue. La destination est sauvegardée avant, puis relue après : c'est l'empreinte de chaque fichier qui prouve la copie. Une personne décide à la fin. Un transfert ouvert réserve ses deux serveurs (index unique dans `transfers`). Pas d'arrêt ni de démarrage automatique : la coupure reste choisie par une personne. Détails : [TRANSFERTS.md](TRANSFERTS.md).
- **D54. Import depuis un autre hébergeur** (26/12/2026) : même chemin que D53, avec une source en lecture seule (`core.Source`) : un panel Pterodactyl ou Pelican lu avec la clé du client, ou une archive à une adresse `https`. Pas de SFTP, qui demanderait une dépendance de plus. L'accès est chiffré avec `cairn.key`, lié à son transfert, et effacé à la fin. Comme l'adresse vient d'un formulaire et que le panel est celui d'un inconnu, seul Internet est joignable, à chaque connexion. Rien n'est gardé sur la machine de Cairn : l'archive est relue à la source.
- **D55. Demandes des clients** (26/12/2026) : l'espace client reste sans pouvoir sur les systèmes. Une demande d'import n'est qu'une fiche (`portal_requests`), avec l'accès à l'ancien serveur chiffré par `portal.key`, que l'espace client sait sceller sans jamais créer la clé. La console la transforme en transfert quand une personne le décide, et les droits d'infrastructure s'appliquent. L'accès est effacé à la clôture, ou après 14 jours. Réservé au titulaire et désactivé au départ. Détails : [TRANSFERTS.md](TRANSFERTS.md).
- **D56. Procédures d'intervention** (26/12/2026) : une procédure est une liste d'étapes écrite par l'équipe (`runbooks`), reliée au besoin à des codes d'écart. Cairn n'exécute aucune étape : un lien mène à la page où une personne agit, avec sa confirmation habituelle. Une procédure qui agirait seule contournerait ces confirmations, et les automatisations existent déjà pour prévenir. Chaque suivi (`runbook_uses`) garde une copie des étapes du jour : modifier ou supprimer la procédure ne change pas l'historique. Chaque étape répondue porte un nom et une heure ; la première réponse gagne. Permission `runbooks`. Détails : [PROCEDURES.md](PROCEDURES.md).
- **D57. Automatisations dessinées, et procédure ouverte par une règle** (26/12/2026) : chaque règle s'affiche en trois blocs reliés (quand, à condition que, alors), les mêmes que dans le formulaire. Pas de glisser-déposer : il demanderait du JavaScript, et une règle n'a qu'un déclencheur. Une règle peut ouvrir le suivi d'une procédure (`Engine.Open`), sans rien changer ailleurs, donc D24 tient. Un seul suivi ouvert par règle et par procédure, pour qu'un problème qui va et vient n'en crée pas des dizaines. Le suivi porte la permission du déclencheur. Il s'ouvre avant l'écriture de l'historique : un arrêt entre les deux le retrouve au lieu de le perdre.
- **D58. Catalogues d'extensions** (26/12/2026) : le registre est un fichier JSON que chacun peut publier à une adresse https, pas un service central à tenir. Aucun n'est fourni, et Cairn ne les lit qu'à la demande. Un catalogue associe chaque extension à un dépôt GitHub et à la clé qui doit signer ses versions : une archive signée par une autre clé est refusée, même avec « accepter sans signature ». Il ne donne aucun droit : l'approbation des permissions reste la même. La lecture n'atteint que des adresses publiques. Une distribution peut en proposer (`defaults.catalogues`). Détails : [EXTENSIONS.md](EXTENSIONS.md#catalogues).
- **D59. Cession d'un service entre deux clients** (26/12/2026) : trois accords dans l'ordre, celui qui cède (un lien à usage unique, dont seule l'empreinte est gardée), celui qui reçoit (avec son propre compte), puis le premier de nouveau, qui voit à qui il cède. Sans cette dernière étape, un lien intercepté suffirait à prendre un serveur. Aucune adresse e-mail n'est demandée au départ : répondre « pas de compte » dirait qui est client. Cairn n'écrit dans aucun système : les facturations ne savent pas toutes changer le titulaire d'un service, et les conséquences (factures, contrat) sont celles de l'hébergeur. L'équipe l'applique, puis le dit. Collection à part (`portal_handovers`), qu'une version plus ancienne ignore. Fermé au départ. Détails : [PORTAL.md](PORTAL.md#céder-un-service).
- **D60. Export d'un serveur** (26/12/2026) : l'archive est une sauvegarde du panel, relue en entier par Cairn puis transmise au fil de l'eau. Cairn n'écrit pas les fichiers des clients sur sa machine. Le lien signé du node n'est pas donné au navigateur : il expire vite, montre l'adresse du node et échappe à l'historique. Pas de suppression automatique : une archive effacée avant d'être récupérée serait pire qu'une place occupée. Réservé à ceux qui peuvent agir sur l'infrastructure ; un client fait déjà ses sauvegardes dans son panel. Détails : [TRANSFERTS.md](TRANSFERTS.md#exporter-un-serveur).
- **D61. Sauvegardes et domaines apportés par une extension** (26/12/2026) : suite de D52, avec une permission sensible pour chacun, car une extension approuvée pour des serveurs ne l'a pas été pour dire qu'un client est bien sauvegardé. Une source est d'une seule sorte : les parties d'une réponse deviennent des sources distinctes (`<id>`, `<id>/backups`, `<id>/domains`). Une extension ne peut pas reprendre un nom qu'un adaptateur donne déjà, sinon elle détournerait un domaine vers un autre service. Cairn n'interroge ni registre ni certificat pour ces noms : une extension sans accès réseau pourrait sinon faire sortir des données dans un nom de domaine. Une date de sauvegarde dans le futur est refusée.
- **D62. Droits de l'équipe dans une extension** (26/12/2026) : l'extension nomme des droits, un administrateur les donne à des rôles, Cairn les fait respecter sur les pages et les formulaires et dit à l'extension ceux de la personne. Ils ne sont pas des permissions de Cairn : ils n'ouvrent aucune page de la console ni aucune route d'API, et `store.PermXxx` reste une liste fermée. Au départ, seuls les administrateurs les ont. Un droit donné suffit pour envoyer le formulaire qui le demande, même sans le droit d'agir sur ce que l'extension lit : c'est pour cela qu'il a été donné.
- **D63. Un menu par sujet** (26/12/2026) : avec 42 pages, une ligne de menu par page ne se lisait plus. Une ligne réunit les pages d'un sujet, qui deviennent des onglets les unes des autres ; elle ouvre la première que le compte peut lire et prend son nom s'il n'en reste qu'une. Les adresses, les droits et les clés des pages cachées (D51) ne changent pas. Des groupes à déplier ont été écartés : ils cachent les pages sans en réduire le nombre. Les machines de l'hébergeur, les serveurs de ses clients et le réseau ont chacun leur groupe, pour ne pas les confondre. La page Rechercher donne la liste de toutes les pages avec leur rôle.
- **D64. Accueil de l'espace client et réglages apportés par une distribution** (26/12/2026) : la première page réunit ce que les autres pages du même accès montrent déjà, sans nouvelle donnée ni nouveau droit. Si une lecture manque, elle ne dit jamais que tout va bien. Le thème, l'affichage et les liens utiles peuvent venir de la distribution ; un choix identique au sien n'est pas enregistré, pour continuer à la suivre. Une liste de liens vidée exprès reste vide. Liens en `https://` seulement, car des clients les suivent.
- **D65. Une seule action à la fois par base** (26/12/2026) : actions, tâches et étapes d'opérations longues partagent un verrou (`internal/turn`) inscrit dans `meta` (`action`), à part de celui du travail de fond (D33). Deux consoles d'une même base, ou une console et `cairn tasks run`, ne touchent donc plus les systèmes en même temps : la seconde répond « une autre action est en cours », une tâche attend son tour. Préféré à une seconde console en lecture seule, qui aurait retiré une possibilité. Verrou renouvelé toutes les 30 secondes, libre deux minutes au plus après une coupure. Si la base ne répond pas, il ne vaut que pour le processus : une action écrit d'abord son intention dans cette base, donc rien ne se fait sans elle, et la lecture des systèmes continue. Un Cairn plus ancien ignore ce verrou.
- **D66. File d'événements dans la base** (26/12/2026) : chaque événement destiné à une extension est un document de `extension_events`, dont la clé est faite de l'extension et de l'identifiant de l'événement : la base refuse elle-même un doublon. La date du dernier inventaire annoncé est dans `meta` et n'avance qu'une fois ses événements enregistrés ; refaire la comparaison donne les mêmes identifiants, donc une coupure ne perd ni ne répète rien. L'essai est compté avant l'envoi, pour qu'un événement qui fait tomber l'extension soit mis de côté au lieu de la bloquer à chaque démarrage. Livraison « au moins une fois » : Cairn ne peut pas savoir si une extension coupée avait fini. Préféré à un courtier de messages, qui serait un service de plus à installer. Hors des sauvegardes. Pas de nouvelle version de schéma : un Cairn plus ancien ignore cette collection. Détails : [EVENTS.md](EVENTS.md).
- **D67. Opérations en parallèle, réservées par serveur** (26/12/2026) : complète D48 et D65. Chaque type d'opération longue appartient à un groupe (`Pool`) qui a sa limite : une à la fois par défaut, deux copies de serveurs, réglable de 1 à 5 dans la console, six opérations en tout. Une priorité départage celles qui attendent et gagne un niveau toutes les dix minutes, pour que rien n'attende sans fin. Avant de commencer, une opération réserve ce qu'elle touche (`Uses`, `turn.Keys`) : tout ou rien, un document par serveur dans `meta` (`use:…`), libéré tout seul après deux minutes de silence. Une suspension, une réactivation ou un redémarrage prend la même réservation après la confirmation et avant toute écriture, sinon il est refusé. Contrairement au verrou d'action, une base illisible fait refuser : une copie dure des heures et n'a pas d'autre protection. D65 reste : les actions et les tâches passent toujours une par une, à côté des copies, car l'inventaire les lit tous et un Cairn plus ancien ignore ces réservations. Cinquante opérations ouvertes par personne au plus, sauf pour un retour en arrière, qui doit toujours être possible.
- **D68. Espace client : refus au démarrage et un document par client** (26/12/2026) : sur le réseau, `cairn portal` demande à MongoDB ce que son compte peut faire (`connectionStatus`) et ne démarre pas s'il dépasse `deploy/mongo-portal.js`, si les droits ne sont pas appliqués, ou s'il a la clé ou le compte de la console. Un avertissement existait et se perdait dans le journal. `-allow-unsafe` sert à une réparation ; un ancien compte qui lit encore les inventaires est seulement signalé, pour ne pas couper une installation à sa mise à jour. `portal_index` a maintenant un document par client, et l'espace client ne lit que celui-là. Le document commun reste écrit pour qu'un espace client v0.1.0 marche encore ; son champ `split` dit si les autres sont à jour, donc revenir à une console plus ancienne ne laisse pas de données périmées. Un compte MongoDB par client a été écarté : trop à gérer, et la connexion d'un client n'est connue qu'après lecture de la base.
- **D69. Travaux longs des extensions** (26/12/2026) : ce sont des opérations comme les autres (`jobs`, D67), dans la même file, la même page et la même reprise, plutôt qu'une seconde file pour les extensions. L'extension fait le travail dans son propre programme et Cairn attend sa réponse ; elle n'a aucun accès à la file. Le manifeste les déclare (`jobs`) avec une permission à part, `jobs:run`. La reprise seule est à demander (`resume`), car Cairn ne sait pas si un travail peut être refait. Qui peut le voir est noté sur l'opération au départ, pour que la règle tienne encore une fois l'extension retirée. Écartés : laisser une extension choisir sa priorité ou réserver un serveur, ce qui lui permettrait de bloquer les opérations de l'équipe.
- **D70. Composants des pages d'extension** (26/12/2026) : graphiques, tableaux triables, onglets, avancement et confirmation sont décrits par l'extension et dessinés par Cairn, sans HTML ni script, comme les blocs de départ. Le tri, la recherche et les pages d'un tableau se font dans Cairn à chaque affichage : l'extension n'a rien à coder et ne voit pas ce qui est cherché. Un champ `hidden` prend la valeur de la page redessinée au moment de l'envoi, jamais celle du navigateur. Écarté : laisser une extension fournir son HTML ou son script, même isolé dans un cadre.
- **D71. Formulaires d'extensions dans l'espace client** (26/12/2026) : l'espace client dépose l'envoi dans `portal_entries` et la console le prend, au lieu d'un appel direct : le processus exposé reste sans lien avec la console ni avec les extensions (D25). La console ne croit rien de cet envoi et relit la page, l'accès et chaque valeur. Il est traité par un programme lancé pour ce client seul, dont le stockage ne montre que ses clés ; le programme principal les lit et reçoit un événement, ce qui lui permet de proposer une action à l'équipe (D46) sans qu'un client n'agisse sur un système. Un envoi pris n'est jamais rejoué, car l'extension a pu agir avant la panne. Écartés : donner tout le stockage de l'extension au programme d'un client, et laisser le navigateur renvoyer les champs `hidden`.
- **D72. Actions permises d'avance, et demandées par un client** (26/12/2026) : complète D46. Un administrateur peut permettre à une extension, action par action et avec un nombre par heure, que Cairn agisse sans attendre une personne. L'extension fait la même demande dans les deux cas et ne reçoit aucun pouvoir : c'est toujours Cairn qui agit, par le chemin habituel (verrou D65, réservation D67, intention écrite avant, résultat relu), et il relit l'autorisation juste avant. Limité à ce qui se répare seul : le redémarrage et les travaux de l'extension ; une suspension touche à la facturation et attend toujours une personne. Rien n'est coché au départ, donc une installation existante ne change pas. Un client peut faire la demande depuis un formulaire (D71) pour un serveur sûrement à lui et à lui seul, jamais en affichant sa page. `job.run` fait approuver par l'équipe ce que l'extension fait dans son propre système. Écarté : une permission d'agir donnée à l'installation, qui n'aurait eu ni limite ni choix par action.
- **D73. Actions des clients et API client qui agit** (26/12/2026) : complète D25 et D71. Un client peut redémarrer son serveur, par la page ou par l'API, si l'hébergeur l'a permis. L'espace client ne reçoit toujours aucun moyen d'agir : il dépose la demande dans `portal_entries` et la console, qui n'en croit rien, relit réglage, accès, service et serveur avant de passer par le chemin habituel (D65, D67). Agir est un droit à part (`restart`) ; les accès et les jetons gardent la liste écrite à leur création, donc aucun existant ne le gagne. Les pages d'extensions passent aussi par l'API, avec un droit que seul un titulaire peut donner, les mêmes contrôles et la même version à renvoyer que la page. Un `POST` répond tout de suite avec une action à suivre, pour ne pas tenir une connexion pendant un redémarrage. Écartés : un appel direct de l'espace client à la console, et un droit « écriture » unique pour tout.
- **D74. Mesures montrées aux clients** (26/12/2026) : après chaque passage, la console prépare les courbes de chaque service dans `portal_usage`, un document par client et service, effacé après 24 heures sans mesure. Écarté : laisser l'espace client lire l'historique, qui cite toutes les machines et les serveurs des autres (même raison que D35). Seulement pour un serveur sûrement et uniquement à ce client. Pas de réglage : c'est ce que le panel lui montre déjà, sous le droit « Statistiques » qui existait.
- **D75. Un redémarrage n'est vérifié que si le serveur tient** (26/12/2026) : essayé sur un vrai Pterodactyl, un serveur mal réglé repartait puis s'arrêtait six secondes après, et Cairn l'annonçait vérifié. Une fois le nouveau processus vu, Cairn regarde encore 25 secondes, car le panel garde sa réponse 20 secondes. Ce qui n'est pas vu, ou retombe, a son propre état (`unknown`, « Résultat à vérifier ») pour l'équipe, l'extension et le client. La pause de cinq minutes d'une action permise d'avance compte aussi ce qu'une personne vient d'approuver.
- **D76. Le client se sert lui-même de ses sauvegardes** (26/12/2026) : créer, télécharger et restaurer suivent le chemin du redémarrage (D73) : l'espace client dépose, la console relit et agit. Une seule table (`tenant.Actions`) dit pour chaque action le réglage, le droit, la pause et la durée. Seules les sauvegardes du panel sont concernées, désignées par une empreinte : leur numéro ne quitte pas la console, qui vérifie sur le panel que la sauvegarde est bien de ce serveur. Les travaux longs ont leur propre file et ne tiennent pas le verrou des actions. Le lien de téléchargement est un secret : gardé quatre minutes pour celui qui l'a demandé, jamais dans un journal. Après une restauration, l'état du panel est le même en cas d'échec : Cairn lit l'activité du serveur, et annonce un résultat inconnu s'il ne peut pas conclure. Cela vaut aussi pour le retour en arrière d'un transfert.
- **D77. Une extension agit sur les serveurs qu'elle apporte** (26/12/2026) : complète D52 et D61, pour qu'un système que Cairn ne connaît pas n'oblige pas à modifier le noyau. L'extension devient un connecteur : elle mesure, redémarre et gère les sauvegardes, avec une permission pour chacun, sur ses serveurs seulement. Rien de neuf dans les actions elles-mêmes : `action`, l'espace client et les mesures reçoivent un objet qui répond aux mêmes interfaces qu'un adaptateur (`core.Restarter`, `core.Vault`, `core.Meter`), donc le verrou, la réservation, l'intention écrite et la relecture restent ceux de Cairn. Ce que l'extension peut faire est noté sur le serveur (`Server.Does`), pour ne montrer que des boutons qui marchent, sans que l'espace client connaisse les extensions. Un lien de téléchargement doit mener chez un hôte approuvé, sinon l'extension pourrait envoyer un client n'importe où. Écartés : la suspension, qui part de la facturation ; la copie d'un serveur, qui ferait passer ses fichiers par les messages de l'extension ; les clients et les paiements, qui décident de l'accès et des comptes.
- **D78. Un transfert reprend aussi les réglages** (26/12/2026) : complète D53. Les variables de démarrage et les tâches planifiées suivent les fichiers, au choix de la personne, par une interface facultative (`core.Tuner`) : un système qui ne la remplit pas copie toujours ses fichiers.
  Les valeurs ne s'affichent jamais ; celles d'avant sont scellées dans le transfert, écrites avant le premier changement et effacées à la décision. Les tâches arrivent en pause et ne démarrent qu'une fois la copie gardée, sinon deux serveurs feraient le même travail.
  Un refus du panel est listé et n'annule pas une copie dont les fichiers sont bons ; une panne réseau arrête l'étape, qui se reprend. Ports et adresses ne suivent que si une personne les coche. Le service se relie dans un second temps, par le lien manuel existant, avec le droit de changer les réglages.
- **D79. Agent facultatif, qui envoie et ne reçoit rien** (26/12/2026) : complète D36 et D40. `cairn agent` est le même binaire, pour ne pas ajouter un programme à publier et signer. Il pousse ses chiffres chaque minute : la machine n'ouvre aucun port, et la console, si elle est piratée, n'obtient aucun pouvoir sur elle. Préféré à `node_exporter`, qui s'interroge par le réseau et laisserait à chacun le soin de le protéger ; une source Prometheus reste possible comme adaptateur.
  Un jeton par machine, d'un type à part (`cairna_`), qui ne sait qu'envoyer : la machine vient du jeton, jamais du relevé. La collection `agents` garde le dernier relevé, et le `Recorder` le lit comme toute autre source, donc plusieurs consoles peuvent recevoir (D33). `Usage.Extra` marque ce qui complète : ce que Proxmox dit d'une machine passe toujours avant.
  Seuls les relevés de moins de trois minutes comptent ; le silence s'annonce après dix. SMART est laissé de côté : il demande root, et l'agent doit pouvoir s'en passer.
- **D80. Une écriture confirmée est sur le disque** (26/12/2026) : MongoDB répond d'habitude avant d'avoir écrit son journal, jusqu'à un dixième de seconde après. Un essai a coupé la base en pleine saisie : 3 écritures du livre confirmées sur 337 avaient disparu, sans que la chaîne le montre. Cairn demande donc `journal: true` pour toutes ses écritures. Le nombre de serveurs qui doivent l'avoir reste celui de la grappe, et un choix écrit dans l'adresse de la base est respecté. Prix : quelques millisecondes par écriture.
- **D81. Extensions sous Windows : un AppContainer par programme** (26/12/2026) : l'objet « job » limitait la mémoire, pas ce que l'extension lisait. Chaque programme lancé a maintenant son propre conteneur, sans aucune capacité, effacé à la fin : deux programmes d'une même extension, pour deux clients, ne se voient pas.
  Le dossier de l'extension s'ouvre par une capacité au nom calculé depuis son chemin, pour ne pas changer ses droits à chaque lancement. Écarté : le conteneur partagé par extension (mémoire et dossier communs aux clients), un compte Windows dédié (droits d'administrateur) et le mode LPAC (pas essayé avec Python et Node).
  Limites : « Program Files » reste lisible, et le réseau n'est coupé que si le service du pare-feu tourne, sinon Cairn refuse. `allow_unconfined` ne sert plus que là où le conteneur ne peut pas être créé.
- **D82. Options d'une copie de serveur** (26/12/2026) : ce qui est laissé de côté est retiré de la liste des fichiers voulus, donc aussi de la comparaison finale, et n'est jamais supprimé à l'arrivée. La limite de vitesse porte sur les flux de Cairn, pas sur le travail des panels.
  Un départ programmé est une opération en attente avec une heure (`not_before`) : pas de second planificateur, l'annulation et l'historique sont ceux des opérations. Le bilan est gardé avec le transfert, car les opérations s'effacent après 90 jours.
- **D83. Bases d'un serveur copié : par le protocole MySQL, dans une nouvelle base** (26/12/2026) : le panel donne l'accès d'une base, pas son contenu. Cairn s'y connecte avec le compte du serveur, lit dans une transaction figée, écrit dans une base neuve, puis relit les deux côtés et compare une empreinte par table, sans dépendre de l'ordre des lignes.
  Troisième dépendance directe : `github.com/go-sql-driver/mysql`, pilote courant, sans rien d'autre qu'une petite bibliothèque de chiffrement. Écarté : lancer `mysqldump` et `mysql`. Il faudrait les installer partout, et leur client exécute des commandes trouvées dans le texte qu'on lui donne, alors que le nom d'une table ou un commentaire est écrit par le client.
  Chaque base créée est notée, chiffrée, avant d'être remplie : le retour en arrière et la reprise ne suppriment que celles-là, et seulement si elles étaient vides à l'arrivée de Cairn, car un panel rend sans le dire une base du même nom déjà présente sur le serveur MySQL. Un échec sur une base n'annule pas la copie des fichiers.
- **D84. Cloner un serveur : Cairn demande au panel, et ne supprime jamais** (26/12/2026) : `core.Builder` lit de quoi un serveur est fait et en fait créer un pareil sur le même panel. La suite est une copie ordinaire, avec sa vérification et son retour en arrière.
  Le serveur est créé avant l'opération, pendant la requête : une création sans réponse n'est jamais relancée toute seule, sinon il pourrait y en avoir deux. Revenir en arrière vide le nouveau serveur sans le supprimer.
  Cela ne remplace pas la facturation : livrer un serveur payé reste son travail. Écarté : créer sur un autre panel, où ni le type de jeu ni le client n'ont le même numéro.
- **D85. Import par SFTP : une source en lecture seule de plus** (26/12/2026) : même chemin que D54. Pas d'instantané possible : les fichiers sont lus tels quels, deux fois (copie, puis comparaison), et la personne arrête le serveur avant.
  Le mot de passe ne part jamais vers un serveur dont l'empreinte n'a pas été comparée par une personne : Cairn la montre, elle relance. L'empreinte est gardée, chiffrée avec le reste. Réservé à l'équipe : comparer une empreinte se fait avec l'autre hébergeur.
  Deux dépendances directes de plus : `golang.org/x/crypto` (SSH, déjà là par le pilote MongoDB) et `github.com/pkg/sftp`, la bibliothèque courante en Go. Écarté : écrire le protocole à la main, lancer la commande `sftp` de la machine, FTP.
  Complété le 27/12/2026 : une clé SSH privée est acceptée, seule ou avec un mot de passe ; sa phrase secrète reste dans Cairn. Un client peut demander un import par SFTP : l'espace client vérifie la forme de la clé mais ne se connecte à rien, et la comparaison de l'empreinte reste à l'équipe quand le client ne l'a pas donnée. Ce que l'équipe tape ne remplace jamais une empreinte donnée par le client.
- **D86. Exports : reprise du téléchargement et date de suppression** (26/12/2026) : Cairn garde la taille et la somme SHA-256 lues pendant la vérification, et répond aux demandes de reprise. Le node ne sait pas donner la suite d'un fichier : Cairn relit le début et le jette, sans copie sur son disque.
  La date est choisie par la personne, jamais par défaut, et ne concerne que l'archive de l'export. Elle est une opération planifiée ordinaire : visible, annulable, reprise après un arrêt. Un client exporte déjà ses fichiers par « Mes sauvegardes » (D76) : pas de deuxième chemin. Écarté : un lien public vers l'archive, qui rendrait la console joignable de l'extérieur.
- **D87. Une seule écriture DNS : où mène un enregistrement** (26/12/2026) : revient sur « aucune écriture chez Cloudflare », pour les domaines d'un serveur transféré. `core.RecordEditor` ne sait que changer la destination d'un enregistrement existant : ni créer, ni supprimer, ni toucher au reste.
  Il exige la valeur d'avant et n'écrit rien si elle a changé. Une personne choisit chaque valeur, avec les droits infrastructure et réseau. La demande est notée dans le transfert avant l'écriture, pour qu'un arrêt de Cairn n'en cache aucune, et chaque nom peut être remis.
  Le droit d'écriture du jeton reste facultatif : c'est lui qui ouvre la fonction. Écarté : changer les domaines tout seul à la fin d'une copie, et deviner à qui est une adresse partagée.

- **D88. Relations entre extensions** (26/12/2026) : une dépendance peut être facultative, et une extension peut en déclarer d'autres incompatibles. L'incompatibilité vaut dans les deux sens, car l'autre auteur peut ne pas la connaître.
  Une mise à jour qui casserait une extension active est refusée avant de changer quoi que ce soit ; avant, l'autre s'arrêtait au démarrage suivant. Une dépendance facultative n'est pas attendue au démarrage : deux extensions qui se citent s'attendraient sans fin.
  Le retour en arrière n'est pas bloqué par ces règles : il sert à réparer. Un secret d'extension s'efface sans désinstaller, y compris celui d'une ancienne version. Les champs s'ajoutent au contrat `v1`.

- **D89. Plusieurs pages par extension dans l'espace client** (26/12/2026) : elles sont déclarées dans le manifeste, préparées par le même programme lancé pour un seul client, et gardées dans un seul document `portal_pages`.
  Les droits MongoDB de l'espace client ne changent donc pas, une page n'est jamais plus ancienne que les autres, et un espace client plus ancien montre encore la première.
  Un lien ne mène qu'à une page déclarée : l'espace client n'appelle pas l'extension, il ne peut pas en dessiner une à la demande. Écarté : des paramètres dans l'adresse.
- **D90. Créer et essayer une extension** (26/12/2026) : `cairn extensions new` écrit une première extension, `cairn extensions try` la lance avec le vrai superviseur, un stockage en mémoire et un hébergeur inventé.
  Les refus sont donc ceux de Cairn, dans tous les langages, et un auteur n'a besoin ni de MongoDB ni d'une installation. Écarté : un faux Cairn dans le SDK, dont les règles finiraient par différer.
- **D91. Canaux d'une extension** (26/12/2026) : le numéro de version dit le canal (`-beta`, `-rc` : bêta ; tout autre suffixe : développement), sans rien de plus à publier. Le choix se fait par extension, au départ `stable`, et n'installe rien.
  Une version non stable que son auteur a oublié de marquer sur GitHub n'est plus proposée au canal stable. Écarté : un canal écrit dans le manifeste, qui pourrait contredire le numéro.
- **D92. Commandes apportées par une extension** (26/12/2026) : `cairn extensions run` lance le programme une fois de plus, isolé comme les autres, au lieu de demander à `cairn web` : la commande marche même quand il est arrêté, et aucune porte ne s'ouvre entre les deux.
  Elle perd ce que seul `cairn web` tient (alertes, événements, travaux, propositions). Écarté : des commandes au premier niveau (`cairn boutique`), qu'une version de Cairn pourrait prendre un jour.
- **D93. Thèmes ajoutés à l'espace client** (26/12/2026) : un thème est une liste de couleurs que Cairn vérifie et écrit lui-même, jamais du CSS : il ne peut ni cacher un texte, ni appeler un autre site. Le contraste est contrôlé à l'ajout, avec les mêmes règles que les thèmes de Cairn.
  Il est copié dans les réglages de l'espace client, qu'il vienne d'un fichier ou d'une extension : l'espace client ne lit toujours rien des extensions, ses droits MongoDB ne changent pas, et ce que voient les clients ne change que si une personne le demande. Écarté : des feuilles de style libres, et des thèmes pour la console, dont les couleurs portent un sens.
- **D94. Facturation et DNS apportés par une extension** (26/12/2026) : une extension peut lister des clients et des services, les suspendre sur ordre d'une personne, et changer où mène un enregistrement DNS qu'elle a listé. Cairn garde le même chemin que pour ses adaptateurs : intention écrite avant, un seul ordre, relecture.
  Ce qu'elle dit ne suffit jamais à toucher ce qui n'est pas à elle. Relier ses services aux serveurs des panels est une permission à part, et ne prend qu'un serveur libre ; ses adresses e-mail n'ouvrent pas l'espace client ; la suspension automatique des impayés l'ignore. Écarté : les paiements et les factures, qui entrent dans un livre en ajout seul.
- **D95. Copie d'un serveur apporté par une extension** (26/12/2026) : une extension est une source et une destination de plus pour le moteur de D53, qui ne change pas. Ses fichiers passent par ses messages, par morceaux que Cairn demande ou donne un par un : pas de dossier partagé, d'adresse ni de clé à lui confier, et un programme lent ralentit la copie sans remplir la mémoire. Rien de ce qu'elle dit ne prouve la copie : Cairn relit l'arrivée et compare.
- **D96. Onglets et blocs des extensions** (26/12/2026) : complète D49 et D89. Un sous-menu est une ligne d'onglets dessinée par Cairn, comme pour ses propres pages (D63), et non un menu à déplier. Un bloc se place sur une fiche par une liste fermée d'endroits, avec la permission de lire ce que la fiche montre : une extension ne choisit ni l'ordre ni le style. Chez le client, le bloc est préparé à l'avance avec les pages, sans que l'espace client parle à l'extension.
  Les services d'une extension (D94) ne sont plus reliés d'eux-mêmes tant qu'une facturation de Cairn ne répond pas : on ne sait pas alors quels serveurs sont libres.
- **D97. Dépôts GitHub privés** (26/12/2026) : complète D58. Un seul jeton GitHub, en lecture, chiffré comme les autres réglages, sert aux catalogues, à l'installation et aux mises à jour. Il ne part que vers l'API de GitHub, jamais vers l'hôte des fichiers ni vers une adresse https de catalogue : une liste écrite par un tiers ne peut donc pas le recevoir. Pas d'identifiants pour un catalogue hors de GitHub : un seul endroit à protéger, et la signature reste la preuve de l'auteur.
- **D98. Fournisseurs de connexion décrits par une extension** (26/12/2026) : complète D16. Une extension décrit où et comment demander qui est quelqu'un ; elle ne répond jamais elle-même, car l'espace client ne lui parle pas et une réponse d'extension permettrait d'entrer chez n'importe quel client. OAuth 2 sans OpenID Connect est accepté sous cette forme : pas de jeton signé, donc le profil est lu directement par TLS, avec `state` et PKCE. La description est copiée à l'ajout, le secret est scellé avec l'adresse qui le reçoit, et l'identité dépend de l'adresse du profil et du champ choisi. Pour les clients seulement : une extension ne doit pas pouvoir ouvrir la console.
- **D99. Sécurité du compte d'un client** (26/12/2026) : l'historique est une courte liste dans le compte lui-même, et non une lecture du journal d'audit, que l'espace client peut seulement compléter. Aucun nouveau droit MongoDB n'est donc à donner. Désactivé au départ, parce qu'il garde des données personnelles que l'hébergeur doit annoncer.
- **D100. Alertes de consommation d'un client** (26/12/2026) : les seuils et leurs dépassements sont dans le compte du client, et l'espace client les compare lui-même aux courbes que la console lui donne déjà. Ni nouveau droit MongoDB, ni mélange avec les alertes de l'équipe. Le début d'un dépassement est enregistré, pour n'écrire qu'une fois. Le processeur et la mémoire se jugent sur des moyennes d'une demi-heure, pas sur un pic : un serveur qui démarre n'est pas une nouvelle. Les courbes longues viennent des moyennes par heure déjà gardées et ne sont refaites qu'une fois par heure ; elles commencent au plus tôt à la création du service, pour ne pas montrer l'activité d'un client précédent.
- **D101. Textes des e-mails aux clients** (27/12/2026) : chaque e-mail est un texte avec des mots entre accolades, celui de Cairn compris, et non un modèle de programme : rien ne peut être exécuté ni lu depuis un texte. Les mots sont remplacés en une passe, donc un nom qui contient `{lien}` reste tel quel. Les mots sans lesquels le message ne sert à rien sont exigés à l'enregistrement. Texte simple seulement : du HTML demanderait un tri du contenu et arriverait plus souvent dans les indésirables. Même ordre que les thèmes : console, distribution, puis Cairn.
- **D102. Historique des opérations d'un client** (27/12/2026) : une collection à part, `portal_events`, que l'espace client peut seulement lire et compléter ; la console y écrit la fin d'une action. Écartés : lire le journal d'audit, que l'espace client ne doit pas pouvoir ouvrir et qui n'est pas écrit pour les clients, et garder les demandes elles-mêmes plus de 24 heures, car elles portent des liens et des valeurs saisies. Une ligne qui ne peut pas être notée n'annule pas l'opération : l'audit l'a déjà.
- **D103. Incidents dits au client concerné** (27/12/2026) : le document préparé pour chaque client porte des empreintes de ce dont son service a besoin (serveur, node, machine virtuelle, hôte), et l'espace client les compare aux machines des incidents publics. L'incident apparaît donc tout de suite, sans attendre un inventaire, et sans nouveau droit MongoDB. Écartés : une liste de clients touchés écrite par la console à la publication, fausse dès qu'un serveur est déplacé, et le nom des machines dans l'espace client. Désactivé au départ : cela dit à un client qu'il partage une machine avec l'incident. Pas d'incident privé envoyé aux seuls clients touchés : le texte public reste le seul à relire.
- **D104. Tickets dans l'espace client** (27/12/2026) : une liste sans les messages, avec un lien vers le système d'origine, qui reste le seul endroit où lire et répondre. La console la prépare dans `portal_tickets`, effacée au bout d'une heure, parce que l'espace client n'a accès à aucun adaptateur (D35). C'est la seule exception à D18, et elle ne garde que des titres. Un adaptateur la permet avec `core.CustomerDesk`. Écartés : écrire dans un ticket depuis Cairn, qui ferait un deuxième support à suivre, et les tickets reliés à la main.
- **D105. Suivre le fournisseur de connexion** (27/12/2026) : complète D16, pour les clients. Le fournisseur peut tenir à jour le nom et l'adresse, exiger un groupe et être interrogé de nouveau après quelques heures. Il ferme la porte mais ne donne jamais de droit : ni rôle, ni accès à un client. L'adresse ne suit que si le compte avait déjà celle du fournisseur. Pas de jeton de rafraîchissement gardé : fermer la session suffit, et ne laisse aucun secret de plus en base. SCIM écarté pour l'instant : il demande une adresse d'écriture publique et ne sert qu'aux fournisseurs payants.
- **D106. Remettre une sauvegarde gardée ailleurs** (27/12/2026) : le moteur de transfert prend l'archive comme source, au lieu d'un second mécanisme : mêmes vérifications, même sauvegarde préalable, même retour en arrière. Une source le permet avec `core.BackupReader`, que la collecte n'appelle jamais. Conséquence assumée : c'est une copie par-dessus, qui ne supprime pas les fichiers ajoutés depuis. Un client demande, l'équipe lance : le serveur doit être éteint et quelqu'un doit valider le résultat.
- **D107. Compter les joueurs** (27/12/2026) : la console interroge les serveurs de jeux elle-même, avec les demandes publiques des listes de serveurs, et cherche seule celle qui répond. Pas de réglage par jeu : le nom d'un œuf ne dit rien de sûr. Désactivé au départ, car Cairn parle alors aux serveurs des clients et plus seulement aux panels. Garde-fous : jamais l'adresse d'une extension, de la machine elle-même ou d'un lien local ; réponses bornées ; aucun nom de joueur gardé. Un serveur muet n'a pas de mesure, plutôt qu'un zéro.
- **D108. Centre d'incidents et SLA** (27/12/2026) : un incident reste une annonce (`status_notices`) ; son dossier interne (notes, bilan, suites) est à part (`incident_files`), pour que la page publique ne puisse pas le lire. Une panne finie et non déclarée ouvre un incident interne déjà fermé, aux heures mesurées : la déclarer après coup compterait une fausse panne. Les machines, même ajoutées après coup, restent dans l'annonce : la page d'une machine et l'espace client (D103) les lisent là. L'alerte ne va qu'à l'équipe ; un client n'est prévenu que par l'annonce publique. `internal/sla` compte sur les périodes de la page de statut, sans autre mesure : le temps non mesuré n'est ni disponible ni en panne, et « tenu » ou « non tenu » n'est dit que si aucun temps non mesuré ne peut changer le résultat. Une exclusion ne s'efface pas, elle se retire. Une nouvelle sonde s'ajoute comme cible dans `status.Measure` ; les incidents et le SLA suivent.
- **D112. Grands parcs** (27/12/2026) : le dernier inventaire et le livre restent décodés en mémoire, dans `mongostore/cache.go`, car les relire faisait l'essentiel du temps d'une page. Chaque lecture demande quand même à MongoDB si c'est toujours le dernier : une commande ou un autre Cairn peut avoir écrit. Vérifier le livre ne passe jamais par cette copie (`finance.StoredEntries`), sinon une ligne modifiée dans la base resterait invisible. Les pages d'une même liste sont lues par quatre (`httpx.Pages`) ; une page qui manque fait échouer la liste, car un trou ressemblerait à des suppressions. Mesures : [CHARGE.md](CHARGE.md).
- **D114. Essais de restauration** (27/12/2026) : l'essai recharge une sauvegarde dans la base de Cairn, sous un préfixe, et non dans une autre base,
  parce que le compte MongoDB conseillé n'a de droits que sur la sienne. Il part d'une sauvegarde faite à l'instant : sa clé est encore en mémoire,
  donc la tâche tourne seule sans que le mot de passe soit gardé nulle part. Le résultat va dans `restore_tests`. Ce qui empêche l'essai de commencer
  (autre essai en cours, mauvais mot de passe) n'est pas gardé comme un échec de la sauvegarde.
- **D117. Lectures de routine** (27/12/2026) : ce que Cairn lit de ClientXCMS, WHMCS et Pterodactyl ne dit pas ce qui a changé depuis une date. Seule la liste des clients est donc
  gardée entre deux passages (`httpx.Kept`), une heure au plus, et seulement pour la tâche `inventory` (`httpx.Routine`). Services et serveurs sont toujours relus en entier :
  un statut faux coûterait plus cher que la lecture. Voir CHARGE.md.

Notes techniques sur les adaptateurs :

- **ClientXCMS (`suspend`)** : Cairn ne fait pas confiance uniquement au code retour de `POST /api/application/services/{id}/suspend` ; il relit le statut du service et signale tout échec.
- La relecture d'un service passe par `GET /services?filter[id]=…` plutôt que `/services/{id}`.
- WHMCS ne dit pas sur quel panel vit un service : l'option `panel_type` de la source le précise. Le module Pterodactyl pour WHMCS (`pterodactyl/whmcs`) met `external_id = id du service` et écrit `ip:port` dans `dedicatedip`, ce qui alimente D05.
- Si un même serveur est revendiqué par deux services (deux facturations avec le même identifiant), aucun lien automatique n'est créé : il faut passer par `mapping.json`.
- Proxmox : les VM et conteneurs sont rangés à part (`VMs`), pas avec les serveurs de panel, pour ne pas apparaître comme orphelins dans D03. Une seule requête, `GET /api2/json/cluster/resources`.
- Suivi financier (livre des recettes, URSSAF, CFE, rentabilité) : voir [FINANCE.md](FINANCE.md).
