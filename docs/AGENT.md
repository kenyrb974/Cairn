# Agent de supervision

`cairn agent` est facultatif. Il s'installe sur une machine pour donner ce qu'aucun système branché ne dit : ses températures, tous ses
disques, ou l'ensemble de ses mesures quand elle n'est pas dans Proxmox VE. C'est le même programme que la console, lancé autrement :
rien d'autre à télécharger.

## Ce qu'il fait, et ne fait pas

- Il lit `/proc`, `/sys` et la place des disques, ou leurs équivalents de Windows, puis envoie ses chiffres à la console chaque minute.
- Il n'ouvre aucun port et ne reçoit aucun ordre : la console ne lui répond rien.
- Il n'a pas besoin d'être root, ni de `cairn.json`, ni de la base. Il ne connaît que l'adresse de la console et le jeton de sa machine.
- Il refuse le HTTP simple, sauf vers sa propre machine, et vérifie toujours le certificat.
- Linux et Windows. Il occupe environ 25 Mo de mémoire.

`cairn agent -print` montre exactement ce qui serait envoyé, sans rien envoyer.

## Installation

1. La machine doit être connue de Cairn : hôte ou VM Proxmox, node d'un panel, ou machine ajoutée à la main dans **Mes machines**.
2. Dans **Performances et logs > Agents**, choisis-la et crée son jeton (droit `infra` en écriture). Il n'est affiché qu'une fois.
3. Copie le programme `cairn` dans `/usr/local/bin/cairn` de la machine, puis, en root :

```sh
install -d -m 0700 /etc/cairn-agent
echo 'CAIRN_AGENT_URL=https://cairn.example.com' > /etc/cairn-agent/agent.env
cairn agent -unit > /etc/systemd/system/cairn-agent.service
install -m 0600 /dev/null /etc/cairn-agent/token && cat > /etc/cairn-agent/token   # colle le jeton, Entrée, Ctrl+D
systemctl daemon-reload && systemctl enable --now cairn-agent
journalctl -u cairn-agent -n 5                                                      # « first report sent »
```

Le service demande systemd 247 ou plus récent (Debian 11, Ubuntu 22.04). Il tourne sous un compte créé pour lui à chaque démarrage, qui ne possède rien.

- **Certificat d'une autorité privée** : pose-la dans un fichier lisible par tous et ajoute `CAIRN_AGENT_CA_FILE=/chemin/ca.pem` à `agent.env`.
- **Console sous un chemin** : l'adresse le contient, par exemple `https://exemple.fr/admin`.
- **Mise à jour** : remplace le programme, puis `systemctl restart cairn-agent`. Un agent d'une autre version continue de marcher ; la page le signale.
- **Désinstallation** : révoque-le dans la console, puis `systemctl disable --now cairn-agent` et supprime `/etc/cairn-agent` et le service.

## Sous Windows

Copie `cairn.exe` sur la machine, ouvre PowerShell **en administrateur** dans son dossier, puis :

```powershell
.\cairn.exe agent -unit > agent.ps1
powershell -ExecutionPolicy Bypass -File agent.ps1 -Url https://cairn.example.com   # demande le jeton
Get-EventLog Application -Source CairnAgent -Newest 5                              # « first report sent »
```

Le script, que tu peux lire avant, copie le programme dans `C:\Program Files\Cairn Agent` et crée le service `CairnAgent`. Il tourne sous `LocalService`, un compte
sans droits, privé des privilèges dont il n'a pas besoin. Seuls les administrateurs, le système et ce service lisent le jeton.

- **Mesuré** : processeur, mémoire, réseau des vraies cartes, disques qui ont une lettre. Ni les disques amovibles ou réseau, ni ceux verrouillés par BitLocker.
- **Pas mesuré** : températures, santé SMART, RAID et espaces de stockage. Windows les réserve aux administrateurs, ou ne les donne pas.
- **Certificat d'une autorité privée** : ajoute `-CaFile ca.pem`.
- **Mise à jour, ou nouvelle adresse** : relance le script avec le nouveau `cairn.exe`. Le jeton est gardé.
- **Désinstallation** : révoque-le dans la console, puis relance le script avec `-Remove`.
- La console doit être de la même version ou plus récente : une plus ancienne ignore les disques autres que celui du système.

## Ce qui est mesuré

| | Comment |
| --- | --- |
| Processeur, réseau | Moyenne des cinq dernières minutes. Le réseau compte les cartes de la machine, pas ses ponts |
| Mémoire | Sans le cache, que le système rend au besoin, celui de ZFS compris |
| Disques | Chaque disque de la machine d'au moins 1 Go. Ni les disques réseau ni la mémoire. Un pool ZFS compte une fois |
| Températures | Celles que le noyau connaît : processeur, disques NVMe, disques SATA si le module `drivetemp` est chargé |
| Pools ZFS et RAID Linux | L'état que donne le noyau (ZFS 0.8 ou plus récent, `mdadm`) : en bon état, dégradé, hors service. Un RAID qui n'a pas pu démarrer, faute de disques, est hors service. Sans être root |
| Santé des disques | Facultatif, avec `smartctl` : voir plus bas |

- Une machine virtuelle n'a en général aucune température : la page montre un tiret.
- Si Proxmox mesure déjà la machine, ses chiffres restent : l'agent n'ajoute que ce qui manque. Il donne ainsi le disque d'une VM, que Proxmox ne voit pas.
- Les autres disques apparaissent dans « Stockages ». Tout suit les règles de [PERFORMANCES.md](PERFORMANCES.md) : durée, seuils, alertes.
- `drivetemp` interroge le disque : un disque dur mis en veille peut ne plus s'endormir. Ne le charge pas dans ce cas.

## Santé des disques (SMART)

Un disque ne donne sa santé qu'à root, et l'agent n'est pas root. Un second service la demande toutes les heures avec `smartctl` et la laisse dans
`/run/cairn-agent-smart`, où l'agent la lit. Il n'a pas accès au réseau, et ne reçoit rien de l'agent ni de la console.

```sh
apt install smartmontools
cairn agent -smart-unit > /etc/systemd/system/cairn-agent-smart.service
cairn agent -smart-timer > /etc/systemd/system/cairn-agent-smart.timer
systemctl daemon-reload && systemctl enable --now cairn-agent-smart.timer
systemctl start cairn-agent-smart && journalctl -u cairn-agent-smart -n 5   # « 2 disk(s) read »
```

- Un disque en veille n'est pas réveillé : il garde sa dernière réponse.
- Une réponse de plus de trois heures n'est plus envoyée.
- Inutile sur un hôte Proxmox VE : Cairn y lit déjà les disques.

## Alertes

- **Température** : processeur à 90 °C, disque à 70 °C, en moyenne sur un quart d'heure. Les seuils se changent dans **Réglages > Alertes**.
- **Silence** : un agent qui n'envoie rien depuis 10 minutes est annoncé une fois, puis de nouveau quand il revient. Les dix minutes repartent quand la console
  démarre : son propre arrêt ne donne pas d'alerte.
- **Pool ZFS, RAID et santé des disques** : annoncé dès qu'un pool ou un RAID est dégradé ou hors service, qu'un disque s'annonce en panne, qu'un disque dur
  ne lit plus certains secteurs ou qu'un SSD est usé à 90 % ou plus, puis quand c'est réglé. Sans seuil à changer. Sur un hôte Proxmox, les disques suivent déjà les règles `D16` et `D17` : l'agent n'envoie pas une deuxième alerte.

Elles partent sur les canaux qui reçoivent « Machine saturée ou disque bientôt plein » (`capacity`).

## Sécurité

- Un jeton (`cairna_…`) ne sert qu'à envoyer les mesures d'une seule machine. Il ne lit rien, et un jeton d'API n'est pas accepté à sa place.
- Cairn n'en garde que l'empreinte. Création et révocation sont au journal.
- Une machine piratée peut mentir sur ses propres chiffres, rien de plus : les valeurs impossibles sont écartées, les textes affichés tels quels, et l'heure
  est celle de la console.
- La console garde le dernier relevé et l'historique des mesures. Le relevé contient le nom de la machine, son système et ses points de montage.

## Limites

- La santé des disques a été essayée avec les réponses enregistrées de 185 vrais disques (collections publiques de smartctl_exporter et de Scrutiny), pas encore sur une machine ; son service systemd a été vérifié par `systemd-analyze` sans être lancé.
- Sous ZFS, seul l'état du pool est vu, pas les erreurs de lecture qu'il a déjà réparées. Derrière une carte RAID, `smartctl` ne trouve pas toujours les disques.
- Windows : installation, relevé, mise à jour et retrait essayés à chaque version sur un Windows Server jetable de GitHub. Pas sur Windows 10 ou 11.
- Pas de consommation électrique, d'iLO, d'IPMI ni de SNMP.
- Essayé pour de vrai : agent et console en HTTPS avec MongoDB, compte sans droits, service systemd 255 dans un conteneur Ubuntu 24.04.
  Les températures, le RAID et ZFS ont été essayés avec de fausses valeurs et avec les fichiers d'exemple de node_exporter, faute de machine physique.
