# Événements

Cairn compare chaque inventaire enregistré au précédent et annonce ce qui a changé. Une extension reçoit les types listés dans `events`
de son manifeste, si elle a `events:subscribe` **et** la permission du domaine concerné.

```json
{
  "id": "5f0c...",
  "type": "server.created",
  "time": "2026-12-24T12:00:00Z",
  "source": "eu",
  "schema_version": 1,
  "data": { "ref": "pterodactyl:eu:42", "name": "survie", "suspended": false }
}
```

| Type | Quand | `data` | Permission |
|---|---|---|---|
| `inventory.updated` | après chaque nouvel inventaire, en dernier | `collected_at`, nombres, `changes` par type, `truncated` | |
| `source.unreachable`, `source.recovered` | un système connecté ne répond plus, répond de nouveau | `Source` | `sources:read` |
| `server.created`, `server.deleted` | un serveur apparaît, disparaît | `Server` | `inventory:infra` |
| `server.updated` | nom, machine, adresses ou suspension | `before`, `after` | `inventory:infra` |
| `node.unavailable`, `node.recovered` | une machine passe hors ligne, revient | `Node` | `inventory:infra` |
| `backup.completed`, `backup.failed` | une sauvegarde se termine | `Backup` | `inventory:infra` |
| `service.suspended`, `service.reactivated` | un service change d'état chez la facturation | `Service` | `inventory:customers` |
| `drift.detected`, `drift.resolved` | une anomalie apparaît, disparaît | `Issue` | `issues:read` |
| `extension.started`, `extension.stopped`, `extension.failed` | une extension change d'état | `extension`, `version` | |

Les formes `Source`, `Server`, `Node`... sont dans [`sdk/protocol`](../sdk/protocol/protocol.go).

Le type `org.exemple.boutique:order.paid` vient d'une autre extension : voir [Parler à une autre extension](EXTENSION-SDK.md#parler-à-une-autre-extension). `source` est alors son identifiant.

## À savoir

- **Délai** : un événement arrive au rythme des inventaires (toutes les 15 minutes par défaut, réglable dans Tâches automatiques), pas à la seconde. `time` est la date de l'inventaire qui l'a montré.
- **Au moins une fois** : un événement peut arriver deux fois, avec le même `id`. Le SDK écarte ceux déjà traités depuis le démarrage.
- **Dans l'ordre**, un à la fois par extension. Une erreur le fait renvoyer après 1, 4 puis 16 secondes ; ensuite il est abandonné et le journal le dit.
- **Pas de fausse disparition** : si un système ne répond pas, ses serveurs ne sont pas annoncés supprimés.
- **Limites** : 1 000 événements par inventaire (`truncated` dit de relire la liste) et 1 000 en attente par extension, les plus anciens partent en premier.
- **Arrêt** : la file survit à une panne de l'extension, pas à un arrêt de Cairn. Ce qui change pendant l'arrêt n'est pas annoncé. Pour ne rien manquer, relis la liste dans `Start`.

## Les envoyer ailleurs (webhook)

[`examples/cairn-extension-webhook`](../examples/cairn-extension-webhook/main.go) envoie chaque événement en `POST` à une adresse de ton choix.
L'en-tête `X-Cairn-Signature` vaut `sha256=` suivi du HMAC-SHA256 du corps, avec le secret partagé. Côté réception :

```python
import hashlib, hmac
attendu = "sha256=" + hmac.new(secret, corps, hashlib.sha256).hexdigest()
assert hmac.compare_digest(attendu, entetes["X-Cairn-Signature"])
```

`X-Cairn-Delivery` est l'`id` de l'événement : garde les derniers reçus pour ignorer les doublons.
