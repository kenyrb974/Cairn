# Séparer les conteneurs d'un node

Sur un node Pterodactyl ou Pelican, les serveurs de tous les clients partagent d'ordinaire un seul réseau Docker : par défaut, chacun peut joindre les autres
par leur adresse interne. `cairn netguard` est un programme facultatif, installé sur le node, qui ferme ces passages et n'ouvre que ceux qui sont écrits
dans un plan. C'est le même programme que la console, lancé autrement.

## Ce qu'il fait, et ne fait pas

- **Entre deux conteneurs** des réseaux surveillés : fermé, sauf les liens du plan (de tel conteneur, vers tel conteneur, sur tel port).
- **Vers un port publié sur une adresse privée du node** (`172.18.0.1`, `10.0.0.5`…), comme on le fait pour un serveur caché derrière un proxy : fermé aussi,
  sauf les liens du plan. Le même lien ouvre les deux chemins.
- **Vers la machine elle-même** : les ports donnés par `-protect` (SSH, le démon du panel…) sont fermés aux conteneurs. Les autres ne changent pas.
- **Rien d'autre ne change** : les joueurs arrivent par les ports publiés, les serveurs sortent sur Internet, et un serveur joint toujours un autre par
  son adresse publique, comme n'importe qui sur Internet. Un port publié sur toutes les adresses (`0.0.0.0`) compte comme public.
- **Un node derrière une box ou un routeur** a souvent ses allocations sur une adresse privée (`192.168.1.50`…). Tous ses ports de jeu comptent alors comme
  privés : entre conteneurs, `-enforce` les ferme, sauf les liens du plan. Les joueurs qui arrivent de l'extérieur ou du réseau local ne passent pas par cette règle.
- Il commence par **observer** : il note ce qu'il fermerait, sans rien fermer. Bloquer demande l'option `-enforce`, posée sur la machine.
- Il ne vérifie pas à qui sont les conteneurs : celui qui écrit le plan en répond. Quand le plan vient de la console, c'est elle qui vérifie.

## Deux programmes, chacun avec peu de droits

| | Lit Docker | Change le pare-feu | Réseau |
| --- | --- | --- | --- |
| `cairn-netguard-reader` | oui | non | aucun |
| `cairn-netguard` | non | oui (`CAP_NET_ADMIN`) | aucun |

Le droit de lire Docker vaut le droit root, car Docker ne distingue pas lire et écrire. Le premier programme l'a donc seul, sans réseau, et n'écoute personne :
il écrit les noms et les adresses des conteneurs dans un fichier. Le second lit ce fichier et le plan. Aucun des deux ne tourne en root ni n'ouvre un port.

Les règles sont dans une table nftables à part, `cairn_netguard`. Celles de Docker ne sont jamais touchées.

## Installation

Il faut Linux avec systemd 247, nftables 1.0.2 (Ubuntu 22.04, Debian 12) ou plus récents, et Docker. En root, sur le node :

```sh
apt install nftables
echo br_netfilter > /etc/modules-load.d/cairn-netguard.conf
printf 'net.bridge.bridge-nf-call-iptables = 1\nnet.bridge.bridge-nf-call-ip6tables = 1\n' > /etc/sysctl.d/90-cairn-netguard.conf
modprobe br_netfilter && sysctl --system

install -d /etc/cairn-netguard
printf 'CAIRN_NETGUARD_NETWORKS=pterodactyl_nw\nCAIRN_NETGUARD_OPTIONS=-protect 22,8080\n' > /etc/cairn-netguard/netguard.env
echo '{"links": []}' > /etc/cairn-netguard/plan.json
cairn netguard -users | systemd-sysusers -
cairn netguard -read-unit > /etc/systemd/system/cairn-netguard-reader.service
cairn netguard -unit > /etc/systemd/system/cairn-netguard.service
systemctl daemon-reload && systemctl enable --now cairn-netguard-reader cairn-netguard
journalctl -u cairn-netguard -n 5        # « observes, blocks nothing », puis le nombre de conteneurs
```

`br_netfilter` montre au pare-feu le trafic entre conteneurs d'un même réseau. Sans lui, le programme refuse de démarrer ses règles : elles ne fermeraient
rien. Il agit sur tous les ponts de la machine : sur un hôte Proxmox VE, qui a les siens, installe plutôt le programme dans la VM du node.

### Passer de l'observation au blocage

1. Laisse-le observer au moins une journée, puis lis `cairn netguard -refused` : chaque ligne serait fermée. Les noms sont ceux du moment du refus, même si
   l'adresse a changé de conteneur depuis. Une adresse sans nom veut dire que rien ne prouve à qui elle était : n'en fais pas un lien.
   Si le même conteneur est ensuite refusé vers le nouveau, à la même adresse et au même port, seule cette dernière ligne reste.
2. Un lien voulu, par exemple un proxy et son serveur, va dans le plan. Le nom est celui du conteneur ; chez Pterodactyl et Pelican, l'UUID du serveur.

   ```json
   {"links": [
     {"from": "11111111-1111-4111-8111-111111111111", "to": "22222222-2222-4222-8222-222222222222", "port": 25565}
   ]}
   ```

   `protocol` vaut `tcp`, ou `udp` s'il est écrit. Un lien n'ouvre qu'un sens ; les réponses passent. Le plan est relu dès qu'il change.
3. Ajoute `-enforce` à `CAIRN_NETGUARD_OPTIONS`, puis `systemctl restart cairn-netguard`. Un node à la fois.

`cairn netguard -print` montre les règles sans les écrire.

Un autre pare-feu tourne sur le node ? Sa table reste à lui, et un paquet passe seulement si toutes les tables l'acceptent : ce que l'un ferme, l'autre ne le
rouvre pas. Avant `-enforce`, regarde avec `nft list ruleset` ce qu'il fait du trafic entre conteneurs, et s'il efface toutes les tables en se rechargeant.

### Retirer

```sh
systemctl disable --now cairn-netguard cairn-netguard-reader
cairn netguard -remove                   # sa table, et rien d'autre
userdel cairn-netguard; userdel cairn-netguard-reader
rm -r /var/lib/cairn-netguard-reader /etc/cairn-netguard /etc/systemd/system/cairn-netguard*.service /etc/modules-load.d/cairn-netguard.conf /etc/sysctl.d/90-cairn-netguard.conf
systemctl daemon-reload
```

`br_netfilter` et ses deux réglages restent actifs jusqu'au prochain redémarrage. Ne les retire pas à la main : Docker, ou un autre pare-feu, peut s'en servir.

## Recevoir le plan de la console

Facultatif. Un troisième programme, `cairn-netguard-sync`, demande le plan à la console toutes les 30 secondes et lui donne l'état du node. Lui seul a le
réseau, et il n'a aucun droit sur Docker ni sur le pare-feu : il ne peut écrire que des liens. Aucun port ne s'ouvre sur le node.

Dans la console, « Séparation des serveurs » (droit Infrastructure) : crée le jeton du node, puis choisis les liens. En root, sur le node :

```sh
cat >> /etc/cairn-netguard/netguard.env <<'FIN'
CAIRN_NETGUARD_URL=https://cairn.exemple.fr
FIN
sed -i 's|^CAIRN_NETGUARD_OPTIONS=|&-plan /var/lib/cairn-netguard-sync/plan.json |' /etc/cairn-netguard/netguard.env
(umask 077; cat > /etc/cairn-netguard/token)   # colle le jeton, Entrée, puis Ctrl+D
cairn netguard -users | systemd-sysusers -
cairn netguard -sync-unit > /etc/systemd/system/cairn-netguard-sync.service
systemctl daemon-reload && systemctl enable --now cairn-netguard-sync && systemctl restart cairn-netguard
journalctl -u cairn-netguard-sync -n 5   # « plan received », puis le nombre de liens
```

Une console avec une autorité de certification privée : ajoute `CAIRN_NETGUARD_CA_FILE=/chemin/ca.pem`. Sans HTTPS, le jeton n'est envoyé qu'à la machine
elle-même.

- **Le propriétaire est vérifié par Cairn**, à l'ajout du lien puis à chaque échange, sur le dernier inventaire. Les deux serveurs doivent être sur ce node et reliés avec
  certitude à des services actifs ou suspendus du même client. Sinon le lien n'est pas envoyé, et la page dit pourquoi.
- **Une coupure ne retire rien.** Sans Internet, ou si la console ne répond plus, le dernier plan reçu reste appliqué et la séparation continue. Seule la commande
  `-remove` efface la table : un essai qui surveille le node doit donc juger la séparation avec des sondes locales, pas avec l'accès à Internet.
- **Un jeton n'ouvre que le plan de son node.** La console ne peut pas faire bloquer ni débloquer un node : `-enforce` reste sur la machine.
- **Une extension** peut demander des liens avec la permission `servers:link`, soumis à la même vérification. La page dit laquelle, et tu peux retirer le lien.
- **Si la console s'arrête**, le node garde son dernier plan. Si le panel ou la facturation ne répond pas, un lien reste comme il était.
- **Si le node se tait** plus de dix minutes, ou ne tient plus ses règles à jour, une alerte part, comme pour un agent.

Pour retirer cette partie : `systemctl disable --now cairn-netguard-sync`, `userdel cairn-netguard-sync`, efface `/etc/cairn-netguard/token` et
`/var/lib/cairn-netguard-sync`, puis révoque le jeton dans la console.

## Quand quelque chose s'arrête

| Ce qui arrive | Ce qui se passe |
| --- | --- |
| Un conteneur redémarre avec une autre adresse | Ses liens suivent en une ou deux secondes. L'ancienne adresse n'ouvre plus rien |
| Le plan est illisible ou faux | Il n'est pas appliqué, et le journal le dit. Les liens d'avant tiennent cinq minutes, puis se ferment |
| Un des deux programmes, ou Docker, s'arrête | Pareil : ce qui était fermé le reste, et les liens se ferment dans les sept minutes |
| Quelqu'un efface la table (`nft flush ruleset`) | Elle est remise en dix secondes au plus |
| La machine redémarre | Rien n'est fermé entre le démarrage de Docker et celui du programme, quelques secondes |

Les liens ont une durée de vie exprès : sans personne pour suivre les adresses, celle d'un proxy pourrait passer à un autre client.

## Limites

- Une adresse rendue par un conteneur et reprise par un autre dans la même seconde garde ses liens le temps de la lecture suivante.
- Un conteneur qui a `CAP_NET_RAW` ou `CAP_NET_ADMIN` peut se faire passer pour un autre. Wings retire le premier et ne donne pas le second.
- Seuls les réseaux Docker de type `bridge` se surveillent, pas `macvlan` ni `ipvlan`.
- Un port privé d'un conteneur qui vient de démarrer se ferme une ou deux secondes après, le temps de le lire. L'adresse privée d'une **autre** machine n'est pas
  surveillée : un serveur caché y reste joignable depuis ce node, si le réseau entre les machines le permet.
- Un lien va d'un conteneur à l'autre sur le même node. Entre deux nodes, ou deux hébergeurs, passe par les adresses publiques.
- Un lien retiré dans la console se ferme sur le node en une minute au plus, mais une connexion déjà ouverte n'est refusée qu'à son prochain paquet.

Essayé avec de vrais conteneurs (Docker 29) et les deux services sous systemd 255 dans un conteneur Ubuntu 24.04. La CI refait l'essai à chaque changement
(`TestContainers`). Essayé aussi le 27/12/2026 sur un vrai node Wings (Debian 13, Docker 26.1, nftables 1.1.3), en observation, puis en blocage
pendant deux minutes, avec un autre pare-feu à côté, et retiré. Pas essayé : un blocage de longue durée, une machine qui redémarre, un node chargé, une connexion
SFTP, un vrai jeu avec des joueurs.
