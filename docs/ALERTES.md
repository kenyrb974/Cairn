# Alertes

Cairn prévient sur Discord, Telegram, ntfy, par e-mail ou sur n'importe quel webhook quand :

| Événement | `events` | Quand |
|---|---|---|
| Anomalie grave | `drift` | un écart de gravité haute apparaît (D01, D02, D09, D10), puis quand il est résolu |
| Source injoignable | `source` | une source ne répond plus à l'actualisation, puis quand elle répond de nouveau |
| Action échouée | `action` | une suspension ou réactivation échoue ou reste à moitié faite, un import de paiements ou une actualisation échoue, une tâche planifiée échoue, ou la suspension des impayés s'arrête d'elle-même (trop de candidats) |
| Incident | `incident` | un incident déclaré ou suivi avec « Prévenir l'équipe » ; une panne mesurée depuis 5 minutes sans incident, puis sa fin |
| Échéance à payer | `due` | 7, 3 et 1 jours avant la date limite, le jour même, puis chaque semaine de retard (tâche planifiée `dues_reminder`) |
| Expiration | `expiry` | un domaine finit dans 30 jours ou un certificat dans 14 (réglable), puis à 14, 7, 3 et 1 jours, le dernier jour, et chaque semaine ensuite ; une fois quand une date attendue reste illisible trois passages de suite ; quand c'est renouvelé (tâche planifiée `expiry`) |
| Copie à valider | `transfer` | la copie d'un serveur est finie et attend que tu la gardes ou que tu reviennes en arrière |
| Avancement des copies | `progress` | une copie de serveur commence ou reprend, avance (au plus un message par quart et toutes les dix minutes), est gardée ou annulée. **Seulement si tu le coches** ou le nommes dans `events` |
| Saturation | `capacity` | un processeur, ou la mémoire d'un hôte ou d'un conteneur, reste à 90 % en moyenne pendant une heure ; un disque atteint 90 % ou sera plein dans 30 jours à son rythme ; un processeur ou un disque est trop chaud ou s'annonce en panne, un RAID est dégradé, ou un agent ne répond plus ; quand c'est terminé (voir [PERFORMANCES.md](PERFORMANCES.md)) |
| Adresse surveillée | `check` | un site, un port ou un nom DNS que tu surveilles ne répond plus, puis quand il répond de nouveau ([STATUS.md](STATUS.md#adresses-surveillées)) |
| Arrêts répétés | `stops` | un serveur ou une machine s'arrête souvent sans que personne ne l'ait demandé |
| Demande d'un client | `request` | un client demande l'import d'un serveur ou une sauvegarde à remettre, deux clients sont d'accord pour une cession, ou un client demande une action par une extension. Le message nomme le service, jamais le client. Un canal qui choisit ses événements doit cocher celui-ci |
| Extension | `extension` | une extension envoie un message, ou s'est arrêtée |

Les canaux se règlent dans la console, ou se déclarent dans la section `alerts` de `cairn.json` (voir `cairn.example.json`). Comme pour les sources,
le fichier ne contient aucun secret : il nomme la variable d'environnement qui contient l'adresse du webhook,
le jeton du bot ou le mot de passe SMTP.

```json
"alerts": {
  "repeat": "6h",
  "channels": [
    {"type": "discord", "url_env": "CAIRN_DISCORD_WEBHOOK"},
    {"type": "telegram", "token_env": "CAIRN_TELEGRAM_TOKEN", "chat_id": "-1001234567890", "events": ["drift", "source"]},
    {"type": "ntfy", "url_env": "CAIRN_NTFY_URL", "events": ["source", "check", "incident"]},
    {"type": "email", "smtp": "smtp.example.com:587", "username": "cairn@example.com", "password_env": "CAIRN_SMTP_PASSWORD",
     "from": "Cairn <cairn@example.com>", "to": ["ops@example.com"], "events": ["action"]},
    {"type": "webhook", "name": "uptime", "url_env": "CAIRN_ALERT_WEBHOOK"}
  ]
}
```

- **Discord** : Paramètres du salon › Intégrations › Webhooks, copie l'URL dans la variable. Les mentions (`@everyone`), la mise en forme et les aperçus de liens sont toujours désactivés.
- **Telegram** : crée un bot avec @BotFather, ajoute-le au groupe ; `chat_id` est l'identifiant du groupe ou du canal.
- **ntfy** : une notification sur le téléphone, par l'application [ntfy](https://ntfy.sh) et un serveur à toi ou public. L'adresse finit par le nom du sujet : `https://ntfy.example.com/cairn`. Sujet protégé : mets-y son jeton d'accès en écriture, `https://:tk_…@ntfy.example.com/cairn`. Sur un serveur public, quiconque connaît le nom du sujet lit tes alertes : choisis ton serveur, ou un sujet protégé. Pannes, adresses surveillées, incidents et saturation partent en priorité haute. Une version de Cairn plus ancienne ne connaît pas ce canal : retire-le de `cairn.json` avant d'y revenir.
- **E-mail** : port 465 en TLS direct, sinon STARTTLS obligatoire (seul un serveur SMTP sur la même machine peut s'en passer). Connexion par `PLAIN` ou `LOGIN` ; OAuth n'est pas géré.
- **Webhook** : un `POST` JSON (`kind`, `title`, `lines`, `resolved`, `time`, `text`) vers l'adresse donnée.
- `events` limite un canal à certains événements (tous par défaut, sauf `progress`). `repeat` rappelle un problème qui dure (6 h par défaut, `"0"` pour ne jamais rappeler).

Une anomalie ou une panne n'est envoyée qu'une fois, puis rappelée selon `repeat`, et un message signale son retour à la normale.
Un message qu'aucun canal n'a pris repart à la lecture suivante, tant que le problème dure.
La surveillance suit chaque actualisation de l'inventaire : `cairn web` la fait seul toutes les 15 minutes, au rythme choisi dans la console.
Un canal en échec est noté dans la sortie de `cairn web` et n'empêche pas les autres.

```sh
go run ./cmd/cairn alert test                 # envoie un message de test sur chaque canal
go run ./cmd/cairn drift -alert               # pour une tâche planifiée : envoie les écarts graves et les sources en erreur
go run ./cmd/cairn web -refresh 15m           # surveille en continu
```

Pour tes propres règles : [AUTOMATIONS.md](AUTOMATIONS.md).
