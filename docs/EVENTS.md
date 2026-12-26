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
| `portal.form` | un client a envoyé un formulaire de cette extension, accepté par elle ; aucune autre ne le reçoit | `customer`, `form` | `portal:form` |
| `extension.started`, `extension.stopped`, `extension.failed` | une extension change d'état | `extension`, `version` | |

Les formes `Source`, `Server`, `Node`... sont dans [`sdk/protocol`](../sdk/protocol/protocol.go).

Le type `org.exemple.boutique:order.paid` vient d'une autre extension : voir [Parler à une autre extension](EXTENSION-SDK.md#parler-à-une-autre-extension). `source` est alors son identifiant.

## À savoir

- **Délai** : un événement arrive au rythme des inventaires (toutes les 15 minutes par défaut, réglable dans Tâches automatiques), pas à la seconde. `time` est la date de l'inventaire qui l'a montré.
- **Au moins une fois** : Cairn ne met jamais deux fois le même `id` en file et note chaque événement traité. Une coupure entre ton travail et cette note peut quand même le renvoyer : `attempt` vaut alors 2 ou plus. Si le faire deux fois serait gênant, enregistre l'`id` avec ton résultat.
- **Dans l'ordre**, un à la fois par extension. Une erreur, ou un arrêt pendant le traitement, le fait renvoyer après 1, 4 puis 16 secondes. Après quatre essais, il est **mis de côté** et le suivant arrive.
- **Mis de côté** : la page de l'extension et `cairn extensions events <id>` montrent la raison. On peut le renvoyer (il passe en fin de file) ou l'oublier. 200 par extension, 30 jours.
- **Droits** : ils sont vérifiés à la mise en file et à la livraison. Une permission retirée entre les deux suffit pour ne rien recevoir.
- **Pas de fausse disparition** : si un système ne répond pas, ses serveurs ne sont pas annoncés supprimés.
- **Limites** : 1 000 événements par inventaire (`truncated` dit de relire la liste) et 1 000 en attente par extension, les plus anciens partent en premier.
- **Arrêt** : la file est dans la base (`extension_events`). Elle survit à une panne de l'extension et à un arrêt de Cairn, et ce qui a changé pendant l'arrêt est annoncé au retour, par comparaison avec le dernier inventaire annoncé. Un aller-retour pendant l'arrêt ne se voit pas.
- **Sept jours** : un événement non livré s'efface après ce délai, et un arrêt plus long n'est pas rattrapé. Une extension désactivée ne reçoit pas ce qui se passe entre-temps. Dans ces cas, relis la liste dans `Start`.
- **Sauvegardes** : la file n'en fait pas partie, pour ne pas annoncer de vieilles nouvelles après une restauration. Le contenu d'un événement traité est effacé tout de suite.

## Les envoyer ailleurs (webhook)

[`examples/cairn-extension-webhook`](../examples/cairn-extension-webhook/main.go) envoie chaque événement en `POST` à une adresse de ton choix.
L'en-tête `X-Cairn-Signature` vaut `sha256=` suivi du HMAC-SHA256 du corps, avec le secret partagé. Côté réception :

```python
import hashlib, hmac
attendu = "sha256=" + hmac.new(secret, corps, hashlib.sha256).hexdigest()
assert hmac.compare_digest(attendu, entetes["X-Cairn-Signature"])
```

`X-Cairn-Delivery` est l'`id` de l'événement : garde les derniers reçus pour ignorer les doublons.
