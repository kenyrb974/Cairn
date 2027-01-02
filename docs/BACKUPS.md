# Cairn : sauvegardes

> Ces sources se branchent aussi dans la console : Réglages › Configuration › Systèmes. Pour un dossier (`dir`), autorise-le d'abord sur la machine, voir [plus bas](#autoriser-un-dossier-dans-la-console).

Cairn liste toutes les sauvegardes qu'il peut lire, où qu'elles soient, les rattache aux VM et aux
serveurs de jeu, et signale ce qui n'est pas sauvegardé à temps.

> Principe : **la collecte liste, elle ne touche à rien**. Chaque source n'envoie que des lectures (GET, ou la
> lecture d'un dossier) et demande les droits les plus faibles possibles. Un fichier n'est ouvert que si
> quelqu'un demande de [le remettre sur un serveur](#remettre-une-sauvegarde-gardée-ailleurs).

## Sources prises en charge

| Type (`type`) | Ce qui est lu | Droits à donner |
|---|---|---|
| `proxmox-backups` | Sauvegardes vzdump des stockages du cluster Proxmox VE (local, NFS, CIFS, PBS monté…) | Jeton API avec `PVEDatastoreUser` sur `/storage` et `PVEAuditor` sur `/vms` |
| `pbs` | Instantanés d'un Proxmox Backup Server, tous les datastores et namespaces, avec l'état de vérification | Jeton API avec `DatastoreAudit` sur `/datastore` |
| `pterodactyl-backups`, `pelican-backups` | Sauvegardes de chaque serveur de jeu (Client API) : réussie, en échec, en cours, verrouillée | Clé **client** (`ptlc_…`) d'un compte administrateur, permission `backup.read` |
| `pufferpanel-backups` | Sauvegardes de chaque serveur d'un PufferPanel 3, sans leur taille. Celles qui ont échoué n'y sont pas | Client OAuth2 d'un compte administrateur, le même que pour la source `pufferpanel` |
| `s3` | Objets d'un bucket S3 : Amazon S3, Backblaze B2, Wasabi, Cloudflare R2, Scaleway, OVHcloud, MinIO… | Clé limitée à `s3:ListBucket` sur le bucket ; `s3:GetObject` en plus pour pouvoir restaurer |
| `gdrive` | Fichiers d'un dossier Google Drive (et ses sous-dossiers), Drive partagés compris | Compte de service, dossier partagé en lecture. Portée `drive.metadata.readonly` pour lister ; `drive.readonly` seulement pour remettre ou vérifier une sauvegarde |
| `dir` | Fichiers d'un dossier local ou monté : partage réseau, NFS, montage SFTP ou rclone (OneDrive, Dropbox, SFTP…) | Lecture du dossier |

Pour un stockage qui n'a pas d'adaptateur (SFTP, OneDrive, Dropbox, FTP…), monte-le avec
[rclone mount](https://rclone.org/commands/rclone_mount/) ou un lecteur réseau, puis ajoute une
source `dir`. Un adaptateur SFTP natif demanderait une dépendance de plus (`golang.org/x/crypto/ssh`) :
il n'est pas inclus pour l'instant.

## Configuration

Comme pour les autres sources, les secrets restent dans des variables d'environnement
(`cairn.env.bat` sous Windows) ; `cairn.json` ne contient que leurs noms.

```json
{"name": "pve-sauv", "type": "proxmox-backups", "url": "https://pve.example.com:8006",
 "token_env": "CAIRN_PVE_TOKEN", "ca_file": "pve-root-ca.pem", "link": "pve", "max_age": "36h"},

{"name": "pbs", "type": "pbs", "url": "https://pbs.example.com:8007",
 "token_env": "CAIRN_PBS_TOKEN", "ca_file": "pbs-ca.pem", "link": "pve"},

{"name": "wings", "type": "pterodactyl-backups", "url": "https://panel.example.com",
 "token_env": "CAIRN_PTERO_CLIENT_TOKEN", "link": "eu"},

{"name": "jeux-sauv", "type": "pufferpanel-backups", "url": "https://puffer.example.com",
 "identifier_env": "CAIRN_PUFFER_ID", "token_env": "CAIRN_PUFFER_SECRET"},

{"name": "b2", "type": "s3", "url": "https://s3.eu-central-003.backblazeb2.com",
 "bucket": "sauvegardes", "prefix": "pve/", "region": "eu-central-003",
 "identifier_env": "CAIRN_B2_KEY_ID", "token_env": "CAIRN_B2_SECRET", "max_age": "8d"},

{"name": "drive", "type": "gdrive", "folder": "1AbCdEfGhIjKlMnOp", "token_env": "CAIRN_GDRIVE_KEY", "max_age": "8d"},

{"name": "nas", "type": "dir", "path": "Z:\\sauvegardes"}
```

Options communes :

- `max_age` : âge maximal toléré de la dernière bonne sauvegarde (`"36h"`, `"8d"`, au moins 1 h).
  Par défaut 48 h, adapté à une sauvegarde quotidienne.
- `link` : nom de la source qui possède les VM ou les serveurs (la source `proxmox` ou le panel).
  Utile quand deux clusters ont des VMID identiques ; sinon un VMID présent dans deux clusters
  n'est pas rattaché.

Options par type :

- `proxmox-backups` : `storage` pour ne lire qu'un stockage (sinon tous ceux qui acceptent le
  contenu « backup »). Un stockage partagé n'est lu qu'une fois. Si un stockage PBS est monté dans
  Proxmox et que tu ajoutes aussi une source `pbs`, ses sauvegardes apparaissent deux fois :
  garde l'une ou l'autre.
- `pbs` : `datastore` pour n'en lire qu'un. Jeton au format `utilisateur@royaume!jeton:secret`.
- `pterodactyl-backups` : la clé client d'un administrateur liste tous les serveurs
  (`?type=admin-all`) ; avec un compte ordinaire, seuls ses serveurs sont lus. Pelican
  fait de même (essayé avec la 1.0.1). Le panel refuse de donner les
  sauvegardes d'un serveur suspendu, en installation ou en maintenance : Cairn le signale, lit les
  autres, et ne compte pas ce serveur en retard (`D11`) tant qu'il ne peut pas le savoir.
- `pufferpanel-backups` : identifiant du client dans `identifier_env`, secret dans `token_env`. `link` n'est utile qu'avec
  plusieurs PufferPanel. Le panel garde ces fichiers sur le node du serveur : si le node est perdu, elles le sont aussi, sauf
  si tu copies ce dossier ailleurs. Un échec ne laisse pas de trace dans sa liste : Cairn ne le voit qu'au retard (`D11`).
- `s3` : `bucket` (obligatoire), `prefix`, `region` (défaut `us-east-1` ; R2 : `auto`),
  `addressing` : `"path"` (défaut, `endpoint/bucket`) ou `"virtual"` (`bucket.endpoint`).
  `identifier_env` contient l'identifiant de la clé, `token_env` son secret. Signature AWS v4
  faite avec la bibliothèque standard (vérifiée sur l'exemple officiel d'AWS).
- `gdrive` : `folder` est l'identifiant à la fin de l'adresse du dossier ; `drive` celui d'un
  Drive partagé, s'il y a lieu. La variable de `token_env` contient la clé JSON du compte de
  service, ou le chemin du fichier (garde-le hors du dépôt).
- `dir` : `path` (obligatoire). Les fichiers et dossiers cachés sont ignorés, la profondeur est
  limitée à 6 niveaux.

### Autoriser un dossier dans la console

Un compte de la console ne peut pas choisir n'importe quel chemin : s'il était volé, il permettrait de parcourir le disque du
serveur. La personne qui installe Cairn donne donc la liste des dossiers permis dans la variable `CAIRN_BACKUP_DIRS`, puis redémarre Cairn :

```sh
CAIRN_BACKUP_DIRS=/srv/backups:/mnt/nas          # Linux : séparés par « : »
set "CAIRN_BACKUP_DIRS=D:\sauvegardes;Z:\nas"    # Windows, dans cairn.env.bat : séparés par « ; »
```

Il faut des chemins complets, et jamais un disque entier (`/`, `D:\`) : les autres valeurs sont ignorées. Avec Docker, c'est le chemin vu
depuis le conteneur (`/backups`). La console propose ensuite ces dossiers dans une liste. Retirer un dossier de la variable
arrête sa lecture au redémarrage suivant.

### Créer le compte de service Google Drive

1. Dans Google Cloud Console, crée un projet, active l'API Google Drive.
2. Crée un compte de service, puis une clé JSON pour ce compte.
3. Dans Google Drive, partage le dossier des sauvegardes avec l'e-mail du compte de service,
   en lecture seule.
4. Mets le chemin de la clé dans `cairn.env.bat` : `set "CAIRN_GDRIVE_KEY=C:\Users\toi\.cairn\gdrive-sa.json"`.

Cairn signe lui-même le jeton (JWT RS256) et ne l'envoie qu'à `https://oauth2.googleapis.com/token` ;
le `token_uri` du fichier est ignoré.

## Rattachement aux VM et serveurs

Chaque sauvegarde porte, si la source le sait, ce qu'elle protège :

- Proxmox et PBS donnent le VMID ;
- Pterodactyl et Pelican donnent l'UUID du serveur ;
- pour S3, Drive et les dossiers, Cairn reconnaît les noms connus : `vzdump-qemu-100-…`,
  `vzdump-lxc-200-…` (VMID), et les chemins `<uuid du serveur>/<uuid>.tar.gz` des sauvegardes
  S3 de Wings.

Le rattachement ne se fait que s'il désigne une seule VM ou un seul serveur.

Une VM ou un serveur n'est **suivi** que si au moins une sauvegarde est rattachée à sa source
(son cluster ou son panel). Une VM sans aucune sauvegarde dans un cluster suivi est en retard ;
un cluster sans aucune sauvegarde n'est pas suivi, et n'est donc pas signalé VM par VM.

## Remettre une sauvegarde gardée ailleurs

Quand le panel a perdu ses sauvegardes, ou le serveur lui-même. Pour les sources `s3`, `gdrive` et `dir`, et les archives `.tar.gz`, `.tgz` ou `.zip`
des fichiers d'un serveur de jeu (celles de Wings, par exemple). Le panel doit être Pterodactyl ou Pelican, avec sa clé client.

**Serveurs des clients › Sauvegardes › Restaurer…** ouvre le même parcours qu'un [import](TRANSFERTS.md#importer-depuis-un-autre-hébergeur) :

1. Choisis le serveur qui reçoit : le même, ou un autre, vide. Il doit être **éteint**. Retape son numéro.
2. Son panel le sauvegarde d'abord, puis Cairn envoie les fichiers et compare le résultat.
3. Tu essaies, puis tu **gardes** ou tu **reviens en arrière**.

- Un fichier de même nom est remplacé, les autres restent, sauf si tu demandes de les [retirer](TRANSFERTS.md#serveur-darrivée-qui-a-déjà-servi). Les bases de données et les ports ne sont pas dans l'archive.
- Cairn lit l'archive plusieurs fois et n'en garde rien : un stockage qui fait payer la sortie la comptera à chaque lecture.
- Pas pris en charge : archives chiffrées, VM de Proxmox et de PBS.
- Google Drive : si le partage interdit de télécharger, Cairn le dit et ne fait rien. Essayé avec un faux Google Drive seulement.
- Un client peut le demander, si tu coches la case dans **Réglages > Espace client** : voir [PORTAL.md](PORTAL.md#sauvegardes-en-libre-service).

## Vérifier qu'elles se lisent

Un panel peut annoncer une sauvegarde réussie dont le fichier est abîmé, coupé ou effacé de la machine. La tâche **Vérifier les sauvegardes des
serveurs** (Réglages › Configuration › Tâches, ou `backup_check` dans `tasks.json`) lit en entier la dernière sauvegarde de chaque serveur de jeu,
sommes de contrôle comprises, sans rien garder ni rien restaurer. Elle est éteinte au départ.

- **Ce qui est lu** : les sauvegardes de Pterodactyl et de Pelican, avec la clé client de la source du panel, et les archives `.tar.gz`, `.tgz` et `.zip` des
  sources `s3`, `gdrive` et `dir` rattachées à un serveur. Pas encore : archives chiffrées, VM de Proxmox. PBS vérifie lui-même les siennes.
- **Abîmée** : la vérification est ratée, l'anomalie `D12` apparaît à la lecture suivante des systèmes et part sur tes alertes. Un client qui voit ses sauvegardes le voit aussi.
- **Non lue** : coupure, clé refusée, archive trop grande. Cairn n'en conclut rien et recommence au passage suivant.
- **Limite** : 20 Go par passage au départ, quatre heures au plus. Ce qui n'a jamais été lu passe d'abord ; une sauvegarde qui reste la dernière est relue après 30 jours.
  Un stockage qui fait payer la sortie compte chaque lecture.

Une archive lisible ne prouve pas que le jeu démarre : pour cela, [clone le serveur](TRANSFERTS.md#environnement-de-test) de temps en temps.

## Règles d'écart

| Code | Règle | Gravité |
|---|---|---|
| `D11` | VM, conteneur ou serveur suivi sans bonne sauvegarde plus récente que `max_age` | moyenne |
| `D12` | La dernière sauvegarde d'une VM, d'un conteneur ou d'un serveur a échoué, ou sa vérification (par PBS ou par Cairn) a échoué | haute |
| `D13` | Source de sauvegarde sans sauvegarde réussie plus récente que son `max_age` (ou vide) | moyenne |

`D11` et `D13` ne sont pas évaluées si une source de sauvegarde a échoué. Les âges sont mesurés à
l'heure de la collecte.

## Où les voir

- Console : **Serveurs des clients › Sauvegardes** (rôles CEO, staff, technicien ou `infra`) : sources, VM et serveurs en retard,
  liste filtrable de toutes les sauvegardes.
- CLI : `cairn backups` (les 50 plus récentes ; `-n 0` pour tout, `-source nom`, `-json`),
  `cairn backups -coverage` (dernière sauvegarde de chaque VM et serveur), `cairn drift` (D11 à D13).
- API (droit `infra`) : `GET /api/v1/backups` (filtres `q`, `source`, `state`, `target`, `age`) et
  `GET /api/v1/backups/coverage` (filtre `state` : `failed`, `stale`, `ok`, `uncovered`).
