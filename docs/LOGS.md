# Cairn : recherche dans les logs

La page **Mes machines › Logs** cherche un mot, une erreur ou une phrase dans les journaux de tes machines et de leurs services.

> Principe : **lire là où les logs sont déjà, sans copie**. Tes machines envoient leurs logs à [Loki](https://grafana.com/oss/loki/),
> un outil libre. Cairn interroge Loki au moment de la recherche et n'enregistre aucune ligne.

## Qui voit quoi

| Sujet | Règle |
|---|---|
| Accès | Permission `logs`, donnée aux rôles Technicien et Administrateur. Ni le CEO, ni le staff, ni un jeton d'API |
| Sans compte | La page ne lit rien : Cairn doit savoir qui lit |
| Mots de passe, jetons, clés | Toujours masqués quand ils sont reconnus |
| Adresses IP, e-mails, noms de domaine, joueurs | Masqués par défaut ; une case les affiche, et l'historique le note |
| Historique des actions | Chaque recherche : qui, quand, machine, service, période, nombre de lignes. Jamais le texte cherché |

Le masquage reconnaît des formes et des noms de champs (`password=…`, `Authorization: …`, adresses `https://nom:secret@…`). Un secret
écrit seul, sans rien autour, peut lui échapper : ne le considère pas comme une garantie. Le texte cherché est dans l'adresse de la page, donc dans
l'historique du navigateur et dans les journaux d'accès de ton reverse proxy.

## Installer Loki

Les fichiers prêts à copier sont dans [`deploy/loki`](../deploy/loki).

1. **Sur la machine de Cairn** : copie `compose.yaml` et `loki.yaml` dans un dossier, puis `docker compose up -d`.
   Loki n'écoute que sur `127.0.0.1:3100`, car il n'a pas de mot de passe à lui.
2. **Si d'autres machines envoient leurs logs** : ajoute le bloc de `Caddyfile` à ton Caddy, avec ton nom de domaine et le résultat de
   `caddy hash-password`. Seul l'envoi est ouvert, en https : personne ne peut lire les logs par cette adresse.
3. **Sur chaque machine** : installe [Grafana Alloy](https://grafana.com/docs/alloy/latest/set-up/install/), copie `config.alloy` dans
   `/etc/alloy/`, mets l'adresse de l'étape 2 et le mot de passe en clair dans `/etc/alloy/loki-password`, lisible par le seul compte `alloy`. L'exemple envoie tout le
   journal du système (systemd), et range sous un seul nom les services créés à chaque connexion (`session`, `run`, `docker`). Si rien n'arrive, vérifie que `alloy` fait partie du groupe `systemd-journal`.
4. **Dans Cairn** : Réglages › Configuration › Systèmes › Loki, adresse `http://127.0.0.1:3100`, puis « Tester et enregistrer ».

Promtail, l'ancien outil d'envoi, n'est plus maintenu depuis mars 2026. S'il tourne déjà chez toi, la recherche marche avec, mais prévois
de passer à Alloy.

L'agent de supervision de Cairn n'envoie que des mesures, jamais de logs.

### Tu as déjà un Loki

Ailleurs que sur la machine de Cairn, l'adresse doit être en `https`. Remplis l'utilisateur et le mot de passe de ton reverse proxy, ou
seulement le jeton. « Espace Loki » est l'en-tête `X-Scope-OrgID`, utile si `auth_enabled` est actif.

Cairn trouve seul les étiquettes de la machine (`host`, `hostname`, `node`, `instance`…) et du service (`unit`, `container`, `app`, `job`…). Si
les tiennes ont un autre nom, écris-le dans le formulaire.

Avec `cairn.json` :

```json
{"name": "logs", "type": "loki", "url": "https://loki.example.com", "identifier_env": "CAIRN_LOKI_USER", "token_env": "CAIRN_LOKI_PASSWORD",
 "host_label": "host", "service_label": "unit"}
```

## Combien de temps les logs sont gardés

C'est Loki qui efface, selon `retention_period` dans `loki.yaml` : 30 jours dans l'exemple. Les logs contiennent des données personnelles (adresses IP,
comptes) : choisis une durée que tu peux justifier et note-la dans ton registre. Une obligation légale peut en imposer une autre pour certains journaux ;
Cairn ne la connaît pas.

## Chercher

- Chaque ligne doit contenir **tous** les mots, sans tenir compte des majuscules. Des guillemets gardent une phrase : `"out of memory"`.
- « Erreurs » cherche des mots comme `error`, `failed`, `fatal` ou `exception` dans le texte : tous les programmes n'indiquent pas de niveau.
- L'heure d'une ligne ouvre ce qui s'est passé au même endroit, une minute avant et une minute après.
- 200 lignes par page, 30 jours au plus par recherche, 25 secondes au plus.

## Limites

- Les logs des consoles de jeu ne sont pas dans le journal du système : il faut ajouter à Alloy la lecture des conteneurs (`loki.source.docker`).
- Cairn ne prévient pas quand une erreur apparaît dans les logs.
- Essayé avec Loki 3.7.11 et Alloy 1.23.0, sur des lignes inventées. Pas encore essayé sur de vraies machines.
