# Écrire une extension

Il faut savoir écrire un petit programme, pas connaître Cairn. En Go, le paquet `sdk` fait le dialogue ;
dans un autre langage, il suffit de lire et d'écrire des lignes JSON ([plus bas](#sans-le-sdk)).

## Commencer en une commande

```sh
cairn extensions new compteur -id org.exemple.compteur -author "Moi"      # en Go ; -lang python pour Python
```

Le dossier contient une extension qui marche : le manifeste, une page avec un tableau, un réglage, et un `LISEZMOI.md` avec les commandes à taper.
`-portal` ajoute une page pour les clients. Choisis bien l'`id` : il ne changera plus. Pour la voir tourner sans installer Cairn : [Essayer](#essayer).

## La première, en Go

Ou à la main : un dossier, deux fichiers.

`cairn-extension.json`, ce qu'elle est et ce qu'elle demande :

```json
{
  "$schema": "https://raw.githubusercontent.com/kenyrb974/Cairn/main/docs/extension-manifest.schema.json",
  "manifest_version": 1,
  "id": "org.exemple.compteur",
  "name": "Compteur",
  "description": "Compte les serveurs.",
  "version": "1.0.0",
  "author": "Moi",
  "license": "Apache-2.0",
  "compatibility": { "api_version": "v1" },
  "runtime": {
    "type": "process",
    "protocol": "jsonrpc-stdio",
    "commands": { "linux/amd64": "bin/linux-amd64/compteur", "linux/arm64": "bin/linux-arm64/compteur" }
  },
  "permissions": ["inventory:infra", "ui:page"],
  "ui": { "menu": "Compteur" }
}
```

`main.go` :

```go
package main

import (
	"context"
	"fmt"

	"github.com/kenyrb974/cairn/sdk"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

func main() {
	sdk.Run(sdk.Extension{
		Page: func(ctx context.Context, c *sdk.Cairn, p protocol.PageParams) (*protocol.View, error) {
			servers, err := c.Servers(ctx)
			if err != nil {
				return nil, err
			}
			return &protocol.View{Title: "Compteur", Blocks: []protocol.Block{
				{Type: "text", Text: fmt.Sprintf("%d serveurs", len(servers))},
			}}, nil
		},
	})
}
```

Puis, dans ce dossier :

```sh
go mod init exemple.org/compteur && go get github.com/kenyrb974/cairn/sdk@main
go run github.com/kenyrb974/cairn/sdk/cairn-build   # compile pour chaque plateforme, dans dist/
cairn extensions validate dist                      # dit ce qui ne va pas
cairn extensions pack dist                          # compteur-1.0.0.tar.gz
cairn extensions install compteur-1.0.0.tar.gz -allow-unsigned
cairn extensions enable org.exemple.compteur
```

La page est dans le menu, groupe Extensions. Pour aller plus loin, copie
[`examples/cairn-extension-example`](../examples/cairn-extension-example/main.go) : chaque fonction y montre une possibilité.

## Le manifeste

Le schéma complet est dans [`extension-manifest.schema.json`](extension-manifest.schema.json) ; un éditeur comme VS Code le lit et propose les champs.
Un champ inconnu est refusé : une faute de frappe ne passe pas inaperçue.

| Champ | Rôle |
|---|---|
| `id` | nom inversé d'un domaine à toi, en minuscules, trois parties au moins. Il ne change jamais. |
| `version` | `MAJEUR.MINEUR.CORRECTIF`. Une mise à jour doit être plus grande. |
| `compatibility.api_version` | `v1` |
| `compatibility.cairn` | versions de Cairn acceptées, par exemple `>=0.3.0` (facultatif). Une bêta vient avant sa version : pour l'accepter, écris `>=0.3.0-beta.1` |
| `repository` | `proprietaire/depot` sur GitHub, où chercher les mises à jour |
| `runtime.commands` | un programme par plateforme, ou `any` |
| `runtime.interpreter` | `python3` ou `node`, si le programme est un script ; il doit être installé sur la machine de Cairn. Sous Windows, le raccourci « python3 » du Microsoft Store ne compte pas |
| `runtime.resources` | `memory_mb` (128 par défaut, 1024 au plus), `cpu_percent` d'un cœur en moyenne sur une minute (50, 100 au plus) |
| `permissions` | voir ci-dessous. Demande le moins possible : l'administrateur accepte tout ou rien. |
| `events` | types à recevoir, voir [EVENTS.md](EVENTS.md) |
| `publishes` | événements envoyés aux autres extensions, voir [plus bas](#parler-à-une-autre-extension) |
| `webhooks` | cinq adresses au plus, où d'autres logiciels écrivent : `{"name": "shop", "label": "La boutique"}`, voir [plus bas](#recevoir-un-webhook) |
| `tasks` | `{"name": "check", "every": "1h"}`, une minute au moins |
| `jobs` | dix travaux longs au plus : `{"name": "report", "label": "Rapport", "resume": true}`, voir [plus bas](#les-travaux-longs) |
| `commands` | vingt commandes au plus : `{"name": "orders", "label": "Liste les commandes en attente"}`, voir [plus bas](#ajouter-des-commandes). Champ inconnu de la v0.1.0, qui refuse le manifeste. |
| `themes` | vingt thèmes de l'espace client au plus, voir [plus bas](#apporter-un-thème). Champ inconnu de la v0.1.0, qui refuse le manifeste. |
| `identity` | dix fournisseurs de connexion pour l'espace client au plus, voir [plus bas](#décrire-un-fournisseur-de-connexion). Champ inconnu de la v0.1.0, qui refuse le manifeste. |
| `dependencies` | `{"id": "org.exemple.autre", "version": "^1.2.0"}` : l'autre doit être installée et démarre avant. Avec `"optional": true`, tu marches aussi sans elle : Cairn n'attend pas son démarrage, et vérifie sa version seulement quand elle est active. |
| `conflicts` | `{"id": "org.exemple.jumelle", "version": "<2.0.0", "reason": "elles dessinent la même page"}` : les deux ne tournent jamais ensemble, quelle que soit celle qui le déclare. Sans `version`, toutes les versions. Champ inconnu de la v0.1.0, qui refuse le manifeste, comme `optional`. |
| `rights` | droits à donner par rôle dans l'extension, 20 au plus : `{"name": "orders", "label": "Gérer les commandes"}`, voir [plus bas](#les-droits-de-léquipe) |
| `config` | réglages remplis par l'administrateur : `string`, `secret`, `number`, `bool`, `url` |
| `ui` | `menu`, nom de la page ; `pages`, six autres entrées du menu au plus : `{"path": "notes", "label": "Notes"}`, avec un `right` si elle est réservée ; `widget`, titre du bloc du tableau de bord ; `portal`, nom de la page dans l'espace client ; `portal_pages`, six autres au plus. [Onglets](#ranger-ses-pages-en-onglets) (`under`), [blocs sur les fiches](#blocs-dans-les-fiches-et-chez-les-clients) (`widgets`) et sur l'accueil des clients (`portal_widget`). `portal_shared` et `owner_only` : [collaborateurs](#ouvrir-la-page-aux-collaborateurs) |
| `translations` | les textes du manifeste dans une autre langue : `{"en": {"Boutique": "Shop"}}`. Un texte sans traduction reste tel quel ; une traduction dont le texte n'existe pas est refusée. |

## Les permissions

| Permission | Donne |
|---|---|
| `inventory:infra` | `Servers`, `Nodes`, `Backups`, sans adresse e-mail. `Endpoints` donne les adresses et les ports d'un serveur, `UUID` son identifiant long dans le panel, qui est aussi le nom de son conteneur |
| `inventory:customers` | `Customers`, `Services`, avec noms et adresses e-mail ; le serveur de chaque service (`Service.Server`) seulement avec `inventory:infra` en plus |
| `inventory:network` | `Domains`, `Tunnels` |
| `inventory:provide` | `Collect` : ajouter les serveurs et les machines d'un autre système, voir [plus bas](#apporter-des-données) |
| `inventory:provide-backups` | `Collect` : ajouter des sauvegardes |
| `inventory:provide-domains` | `Collect` : ajouter des noms de domaine et leurs enregistrements |
| `inventory:provide-billing` | `Collect` : ajouter les clients et les services d'une facturation, voir [plus bas](#apporter-une-facturation) |
| `inventory:link` | relier ces services aux serveurs des panels de Cairn |
| `services:suspend` | `Connector.Suspend`, `Unsuspend`, `Service` : suspendre un service ajouté, quand Cairn le demande |
| `payments:provide` | `Connector.Invoices` : donner les factures et les paiements de cette facturation, voir [plus bas](#donner-les-factures-et-les-paiements). Demande `inventory:provide-billing` |
| `domains:write` | `Connector.SetRecord` : changer où mène un enregistrement ajouté, quand Cairn le demande, voir [plus bas](#changer-un-enregistrement-dns) |
| `inventory:provide-usage` | `Connector.Usage` : mesurer les serveurs et les machines ajoutés, voir [plus bas](#agir-sur-les-serveurs-apportés) |
| `servers:restart` | `Connector.Restart` : redémarrer un serveur ajouté, quand Cairn le demande |
| `servers:files` | `Connector.OpenBackup`, `Unpack`, `DeleteBackup` : [copier ses serveurs](#copier-un-serveur-apporté) vers un autre, ou l'inverse. Demande `servers:backups` |
| `servers:backups` | `Connector.Backup`, `Restore`, `Link` : ses sauvegardes, quand Cairn le demande |
| `sources:read` | `Sources` : état des systèmes connectés. Pour un système en panne, `KeptAt` est la date de sa dernière réponse : les listes gardent ce qu'il disait alors |
| `issues:read` | `Issues` : anomalies |
| `transfers:read` | `Transfers` : avancement des transferts de serveurs, voir [plus bas](#suivre-les-transferts) |
| `events:subscribe` | les événements des domaines qu'elle peut lire |
| `events:publish` | `Publish`, envoyer un événement aux autres extensions |
| `webhooks:receive` | recevoir les messages d'autres logiciels |
| `tasks:schedule` | les tâches du manifeste |
| `jobs:run` | lancer les travaux longs du manifeste, voir [plus bas](#les-travaux-longs) |
| `cli:command` | les commandes du manifeste, voir [plus bas](#ajouter-des-commandes) |
| `alerts:publish` | `Alert`, dix par heure |
| `actions:propose` | `Propose`, `Proposals` : demander une action, y compris pour un client, voir [plus bas](#proposer-une-action) |
| `ui:page`, `ui:widget` | des pages, un bloc du tableau de bord |
| `ui:form` | des formulaires dans ses pages, voir [plus bas](#les-formulaires) |
| `portal:page` | une page par client dans l'espace client, voir [plus bas](#la-page-dun-client) |
| `portal:form` | des formulaires dans cette page, et un stockage à part pour chaque client, voir [plus bas](#un-formulaire-pour-tes-clients) |
| `portal:notify` | `Notify` : prévenir un client, voir [plus bas](#prévenir-un-client) |
| `portal:requests` | le bloc `transfer_request` : [le formulaire de Cairn](#demander-la-copie-dun-ancien-serveur) où un client donne l'accès à son ancien serveur |
| `portal:private-addresses` | les [adresses privées](#ports-et-adresses-privées) du serveur d'un client, dans les plages choisies par l'administrateur |
| `servers:probe` | `Probe` : savoir si un serveur répond, voir [plus bas](#tester-une-connexion) |
| `servers:link` | `Link`, `Links` : permettre à deux serveurs d'un même client de se joindre, voir [plus bas](#relier-deux-serveurs) |
| `api:serve` | répondre sous `/api/v1/extensions/<id>/data/` |
| `network:api.exemple.org` | `Fetch` en HTTPS vers ce nom, s'il mène à une adresse publique |

Il n'y en a pas d'autres. Aucune ne laisse lire la comptabilité, les comptes ni les jetons, et aucune ne fait agir une extension sur les systèmes que Cairn connaît, sauf pour demander un lien entre deux serveurs d'un même client (`servers:link`). Elle n'agit que sur les serveurs qu'elle apporte elle-même, et seulement quand Cairn le lui demande.
Une personne ne voit la page d'une extension que si son rôle permet déjà de lire les mêmes domaines.

Un refus est une erreur ordinaire : `sdk.Code(err) == protocol.CodeForbidden`.

## Ce que Cairn appelle

Toutes ces fonctions sont facultatives et peuvent être appelées en même temps.

| Fonction | Quand | Délai |
|---|---|---|
| `Start` | une fois, en premier. Une erreur est montrée à l'administrateur : dis ce qu'il doit corriger. | 10 s |
| `Event` | à chaque événement. Une erreur : Cairn le renvoie, quatre essais en tout. | 10 s |
| `Tasks[nom]` | à l'intervalle prévu, une à la fois. Si Cairn était arrêté, au retour. | 5 min |
| `Jobs[nom]` | après `StartJob`, un à la fois | 2 h |
| `Commands[nom]` | quand quelqu'un la tape sur le serveur de Cairn, dans un programme à part | 5 min |
| `Page`, `Widget` | quand quelqu'un regarde | 5 s |
| `Form` | quand une personne envoie un formulaire. Une seule fois, jamais rejoué. | 5 s |
| `Webhook` | à chaque message d'un autre logiciel. Une erreur : ce logiciel est prié de réessayer. | 5 s |
| `Collect` | toutes les 5 min, pour l'inventaire | 1 min |
| `Connector.State` | avant et pendant une action | 30 s |
| `Connector.Restart`, `Link` | à la demande d'une personne ou d'un client | 30 s |
| `Connector.Backup`, `Restore` | à la demande d'un client. Réponds à la fin | 12 h |
| `Connector.Usage` | toutes les 5 min | 1 min |
| `Portal` | pour chaque client de l'espace client, dans un programme à part, en français puis en anglais | 10 s par page, en tout |
| `API` | à chaque question. Rends n'importe quelle valeur JSON, ou `sdk.ErrNotFound`. | 5 s |
| `Health` | toutes les 15 s. Trois problèmes à la suite : redémarrage. | 5 s |
| `Stop` | avant l'arrêt | 5 s |

## Les pages

L'extension décrit, Cairn dessine : pas de HTML, donc le thème clair, le thème sombre et le mobile sont gratuits.
Une vue est une liste de blocs :

| `Type` | Champs |
|---|---|
| `heading`, `text` | `Text` |
| `notice` | `Text`, `Tone` (`ok`, `warn`, `error`, `info`) |
| `stats` | `Stats` : `Label`, `Value`, `Tone` |
| `table` | `Columns`, `Rows` |
| `list` | `Items` |
| `links` | `Links` : `Label`, `Path` vers une autre page de l'extension, par exemple `serveurs?page=2` |
| `form` | `Form`, avec la permission `ui:form` |
| `section` | `Text` : commence un nouveau cadre, avec ce titre |
| `tabs` | `Links`, comme `links`. Cairn marque celui de la page ouverte |
| `chart` | `Chart` : `Kind` (`bars`, `lines`), `Title`, `Unit`, `Labels`, `Series`. Une valeur `nil` est un trou ; `protocol.Values(1, 2)` remplit une série |
| `progress` | `Text`, `Done`, `Total`, `Tone` |
| `job` | `Job`, l'`ID` rendu par `StartJob` : état, avancement et résultat, à jour toutes les 3 s si la page n'a rien à remplir |
| `transfer_request` | le formulaire de Cairn pour [copier un ancien serveur](#demander-la-copie-dun-ancien-serveur), dans l'espace client seulement |
| `code` | `Text` montré tel quel, 16 Kio au plus, avec `Title` facultatif, par exemple `velocity.toml`. Un clic sélectionne tout. Pas de secret dedans |

`PageParams.Path` vaut `""` pour la page principale, sinon ce qui suit ; `Query` porte les paramètres, `Lang` vaut `fr` ou `en`.
Au plus 50 blocs, 500 lignes et 12 colonnes par tableau, 4 séries et 120 valeurs par graphique.

**En deux langues.** Écris tes textes dans une langue, et leur traduction dans un fichier, `lang/en.json` : `{"Serveurs": "Servers", "%d suspendus": "%d suspended"}`.

```go
//go:embed lang
var files embed.FS
var texts = sdk.MustTexts(files, "lang")

tr := texts.In(p.Lang)        // dans une page, un formulaire, une page de client…
tr("Serveurs")
tr("%d suspendus", n)         // comme fmt.Sprintf ; une traduction peut changer l'ordre avec %[2]s
```

Une langue sans fichier est celle du programme. Un texte sans traduction reste tel quel, et le journal le dit une fois : `cairn extensions try dist -lang en` montre donc ce qui manque.
En Python, `cairn.texts(params["lang"])` fait la même chose avec le `cairn.py` que crée `cairn extensions new -lang python`. Les textes du manifeste se traduisent dans sa clé [`translations`](#le-manifeste).

**Tableaux.** Avec `Table`, Cairn trie, cherche et découpe lui-même. Donne toujours toutes les lignes, tu n'as rien d'autre à écrire :

```go
{Type: "table", Columns: []string{"Nom", "État"}, Rows: rows, Table: &protocol.TableOptions{
	Name: "servers", Sort: true, Search: true, PageSize: 20,    // avec PageSize : 2 000 lignes au plus
	Tones: map[string]string{"en service": "ok", "suspendu": "warn"}, // ces cases deviennent des états colorés
	Paths: paths,                                               // un par ligne : la première case devient un lien
}}
```

Le tri comprend les nombres avec leur unité. Écris les dates `2026-12-26` pour qu'elles se trient bien.
Dans un bloc du tableau de bord et dans l'espace client, le tableau s'affiche entier, sans tri ni recherche. `job` et `Paths` sont refusés dans l'espace client.
Un Cairn plus ancien refuse une page dont il ne connaît pas un bloc : indique la version voulue dans `compatibility.cairn`.

## Les formulaires

Un bloc `form` décrit les champs. Cairn les dessine, vérifie ce qui est écrit, puis appelle `Form` :

```go
{Type: "form", Form: &protocol.Form{Name: "add", Button: "Ajouter", Fields: []protocol.Field{
	{Name: "text", Label: "Note", Type: protocol.FieldTextarea, Required: true},
}}},

Form: func(ctx context.Context, c *sdk.Cairn, p protocol.FormParams) (*protocol.FormResult, error) {
	if len(p.Values["text"]) < 3 {
		return &protocol.FormResult{Errors: map[string]string{"text": "Écris au moins trois lettres."}}, nil
	}
	return &protocol.FormResult{Message: "Note ajoutée."}, c.Set(ctx, "note", p.Values["text"])
},
```

- Types : `text`, `textarea`, `number`, `date`, `checkbox`, `select` avec ses `Options`, `hidden`.
- `hidden` porte par exemple l'identifiant de l'objet de la page. Tu reçois ce que ta page dit, jamais ce que le navigateur envoie.
- Sans champ, le formulaire est un simple bouton. `Danger` le met en rouge ; `Confirm` ajoute une phrase à cocher, que Cairn exige.
- Pas de champ de mot de passe : un secret est un réglage du manifeste.
- Juste avant, Cairn redemande la page pour connaître ses champs. `Values` a tous ceux du formulaire, vérifiés, et rien d'autre.
- `Errors` réaffiche le formulaire avec ce qui était écrit. Sinon la personne revient sur la page, ou va à `Path`, avec ton `Message`.
- Envoyer demande le droit d'**agir** sur les domaines que l'extension lit, pas seulement de les voir ; ou le [droit de l'équipe](#les-droits-de-léquipe) du formulaire, s'il en a un. Le journal d'audit note qui a envoyé quel formulaire, jamais son contenu.
- Un formulaire ne change que ce que l'extension garde. Pour agir sur un système, il y a toujours [`actions:propose`](#proposer-une-action).
- Dans une page, pas dans un bloc du tableau de bord ni dans l'espace client.
- Un Cairn qui ne connaît pas encore `ui.pages` ou `ui:form` refuse d'installer l'extension : indique la version voulue dans `compatibility.cairn`.

## Les travaux longs

Une page ou un formulaire doit répondre en 5 secondes. Pour un import, un export ou un rapport, lance un travail déclaré dans `jobs` :

```go
Jobs: map[string]func(context.Context, *sdk.Cairn, *sdk.Job) error{"import": func(ctx context.Context, c *sdk.Cairn, j *sdk.Job) error {
	var a args
	if err := j.Decode(&a); err != nil {
		return err
	}
	for i, x := range a.Items {
		if err := ctx.Err(); err != nil { // quelqu'un l'a arrêté
			return err
		}
		// ... le travail ...
		j.Progress(ctx, i+1, len(a.Items)) // sans crainte à chaque tour : le SDK n'envoie que deux fois par seconde
	}
	j.Finish(ctx, len(a.Items), len(a.Items), "Import terminé.")
	return nil
}},

job, err := c.StartJob(ctx, "import", "clé", args{...}) // depuis un formulaire, une tâche, un événement...
```

- Le travail apparaît dans « Opérations », avec son avancement. Le voir et l'arrêter suivent les mêmes droits que tes pages et tes formulaires.
- Un seul tourne à la fois par extension, et trois en tout. 20 peuvent attendre. Même nom et même clé, encore ouvert : `StartJob` rend celui qui existe.
- À l'arrêt demandé, `ctx` se termine : tu as 10 secondes pour finir proprement. Après 2 heures, Cairn l'arrête aussi.
- Avec `resume`, il est relancé tout seul, **depuis le début**, si Cairn ou l'extension s'arrête au milieu. `j.Attempt` dépasse alors 1. Ne le mets que si refaire ne casse rien, et garde où tu en es avec `c.Set`. Sans `resume`, une personne décide de le relancer.
- Une erreur que tu renvoies est définitive et s'affiche dans « Opérations » : n'y mets ni secret ni donnée de client. Les arguments (16 Kio au plus) sont gardés 90 jours en clair dans la base : jamais un secret.
- Une [automatisation](AUTOMATIONS.md#enchaîner-des-étapes) peut le lancer avec des réglages en JSON, dont la référence du serveur concerné, et attendre sa fin. Sans réglages, `Decode` reçoit `null`.
- La limite de processeur du manifeste compte aussi pendant un travail.
- `c.Jobs(ctx)` liste les derniers de ton extension, `c.CancelJob` en arrête un.

## Ajouter des commandes

```go
Commands: map[string]func(context.Context, *sdk.Cairn, []string) (*protocol.View, error){"orders": orders},
```

```sh
cairn extensions run org.exemple.boutique                        # liste ses commandes
cairn extensions run org.exemple.boutique orders -- -avant 2026  # après --, tout est pour elle
cairn extensions run org.exemple.boutique orders -json           # la vue telle quelle, pour un script
```

La réponse est une vue, montrée en texte ; une erreur donne un code de sortie différent de 0. Il faut `cli:command`, et l'extension activée. `cairn web` n'a pas besoin de tourner.
Chaque commande a un programme à part, avec `c.Info.Command` vrai, sans `Start` ni `Stop`. Elle lit l'inventaire, `c.Get`, `c.Set` et `c.Fetch` avec les permissions de l'extension, mais ne peut ni prévenir, ni publier, ni lancer un travail, ni proposer une action.
Le programme habituel peut écrire les mêmes données au même moment. Le journal d'audit garde le nom de la commande, pas ses arguments.

## Apporter un thème

`themes` décrit des thèmes de l'espace client, dans le [même format](PORTAL.md#ajouter-un-thème) que le fichier envoyé depuis la console. Pas de permission à demander, ni de code à écrire : l'extension d'exemple apporte « Océan ».

- Une fois l'extension activée, la console les propose. Un administrateur ajoute celui qu'il veut, puis le choisit.
- Le thème est alors copié : éteindre l'extension ne change rien pour les clients, et une nouvelle version du thème attend un clic.
- Un thème illisible est refusé avec le manifeste : `cairn extensions validate` dit quelle couleur corriger.

## Décrire un fournisseur de connexion

`identity` décrit un service où tes clients ont déjà un compte, pour qu'ils s'en servent dans l'espace client. Pas de permission à demander, ni de code à écrire :

```json
"identity": [{
  "id": "boutique",
  "label": "Ma boutique",
  "help": "Crée une application dans Réglages, API.",
  "oauth": {
    "authorize": "{url}/oauth/authorize",
    "token": "{url}/oauth/token",
    "profile": "{url}/api/me",
    "scopes": ["profile"],
    "subject": "data.id", "email": "data.email", "verified": "data.email_verified_at", "name": "data.name"
  }
}]
```

- `{url}`, au début seulement, est l'adresse que l'administrateur donne : pour un logiciel que chacun installe chez soi. Sinon, une adresse https complète.
- `subject` est un numéro qui ne change jamais et n'est jamais redonné à quelqu'un d'autre : pas un pseudo, ni une adresse e-mail.
- `verified` est vrai, ou contient une date, quand le service a vérifié l'adresse. Sans lui, un client se relie seulement par une invitation ou depuis « Mon compte ».
- Un fournisseur OpenID Connect se décrit avec `"issuer": "https://…"` à la place de `oauth`.

Un administrateur choisit le fournisseur dans **Réglages > Espace client**, voit les adresses contactées et donne le secret. Cairn garde une copie et parle lui-même au service : ton extension ne sait pas qui se connecte, et une nouvelle version ne change pas un fournisseur déjà ajouté.
L'équipe, elle, garde ses mots de passe et OpenID Connect. L'extension d'exemple décrit Discord, jamais essayé avec un vrai compte.

## Recevoir un webhook

Le manifeste déclare l'adresse, un administrateur la crée sur la page de l'extension et la copie dans l'autre logiciel.
Elle a la forme `https://ton-cairn/hooks/<id>/<name>/<secret>`, ne s'affiche qu'une fois, et peut être changée ou fermée.

```go
Webhook: func(ctx context.Context, c *sdk.Cairn, p protocol.WebhookParams) error {
	if !signed(p.Body, p.Headers["x-shop-signature"], c.Config("secret")) {
		c.Logf("signature refusée")
		return nil // inutile qu'il réessaie
	}
	return c.Set(ctx, "last", p.Body)
},
```

- Cairn vérifie le secret de l'adresse, rien d'autre. Si le logiciel signe ses messages, vérifie la signature : `Body` est exactement ce qui a été reçu.
- `POST` seulement, texte UTF-8, 128 Kio au plus. `Headers` garde le type, l'agent et les en-têtes `x-…`, `webhook-…` et `…-signature`, en minuscules ; jamais `Authorization` ni les adresses des intermédiaires.
- Réponse : `204` si ta fonction a réussi, `503` si elle a échoué ou si l'extension est arrêtée. Le message n'est pas gardé par Cairn : c'est à l'autre logiciel de le renvoyer. Il peut donc arriver deux fois.
- Cinq messages par seconde en moyenne, cinquante d'un coup ; au-delà `429`.

## Apporter des données

Avec `inventory:provide`, `inventory:provide-backups`, `inventory:provide-domains` ou `inventory:provide-billing`, une extension relie un système que Cairn ne connaît pas. `Collect` rend la liste complète :

```go
Collect: func(ctx context.Context, c *sdk.Cairn) (*protocol.Collected, error) {
	return &protocol.Collected{
		Nodes:   []protocol.CollectedNode{{ID: "n1", Name: "Hôte 1", Status: "online"}},
		Servers: []protocol.CollectedServer{{ID: "101", Name: "Jeu", NodeID: "n1", IPs: []string{"203.0.113.9"}}},
	}, nil
},
```

- Ce qui manque dans la liste a disparu. Si la lecture échoue, rends une erreur, pas une liste partielle : Cairn garde la dernière.
- Une seule entrée fausse (identifiant en double, adresse IP ou machine inconnue) fait refuser toute la liste, avec la raison au journal.
- 5 000 serveurs et 5 000 machines au plus, dans la limite de 1 Mo par message.
- Un administrateur relie lui-même ces serveurs à un service. Cairn ne les suspend pas. Il ne les redémarre et ne les sauvegarde que par ton [connecteur](#agir-sur-les-serveurs-apportés).
- Sans nouvelle liste depuis 30 min, la source passe en erreur.
- Envoyer une partie sans sa permission fait refuser toute la liste. Chaque partie est une source à part : `<id>`, `<id>/backups`, `<id>/domains`, `<id>/billing`.
- Les paiements et les factures ne passent pas par `Collect` : voir [plus bas](#donner-les-factures-et-les-paiements).

Pour les sauvegardes et les domaines :

```go
Backups: []protocol.CollectedBackup{{ID: "b1", Name: "nuit", Status: "ok", CreatedAt: at, ServerID: "101"}},
BackupMaxAgeHours: 200, // sauvegardes hebdomadaires ; 48 h sinon
Zones: []protocol.CollectedZone{{Name: "example.net", Records: []protocol.CollectedRecord{
	{ID: "r1", Type: "A", Name: "www.example.net", Value: "203.0.113.9"},
}}},
```

- Une sauvegarde dit ce qu'elle protège par `ServerID` (un serveur de la même liste), `Server` (la référence donnée par `Servers`) ou `VMID` (un numéro Proxmox). Sans aucun des trois, Cairn essaie de reconnaître son nom. Les règles D11 à D13 s'y appliquent, et le client voit les sauvegardes de son serveur.
- 20 000 sauvegardes, 1 000 domaines et 20 000 enregistrements au plus : `A`, `AAAA`, `CNAME` et `SRV`. Laisse les autres de côté.
- Les noms sont reliés aux services comme ceux de Cloudflare. Un nom ou une zone que donne déjà un adaptateur lui reste : l'extension ajoute, elle ne remplace pas. Entre deux extensions, la première dans l'ordre des identifiants garde la zone.
- Cairn ne cherche pas l'échéance de ces noms ni de leurs certificats, sauf si un administrateur les ajoute dans Expirations : une simple recherche DNS dirait au propriétaire du domaine ce que contient le nom.

### Apporter une facturation

```go
Customers: []protocol.CollectedCustomer{{ID: "7", Name: "Zoé", Email: "zoe@example.net"}},
Services: []protocol.CollectedService{
	{ID: "10", CustomerID: "7", Name: "Survie", Product: "Minecraft 4 Go", Status: "active", DueDate: due, Server: "pterodactyl:eu:5"},
},
```

- 10 000 clients et autant de services au plus, toujours dans la limite de 1 Mo par message. Un service désigne un client de la même liste.
- `ServerID` relie à un serveur de la même liste. `Server` relie à un serveur d'un panel de Cairn, par la référence que donne `Servers` : il faut `inventory:link`. Sans les deux, un administrateur relie à la main.
- Tu ne prends jamais un serveur déjà relié. Un lien fait par une personne passe avant le tien, et deux services qui veulent le même serveur ne l'ont ni l'un ni l'autre. Tant qu'une facturation de Cairn ne répond pas, tes liens attendent.
- Ces clients entrent dans l'espace client sur invitation. Une adresse e-mail donnée par une extension n'ouvre jamais un compte toute seule.
- La suspension automatique des impayés laisse ces services de côté. Une personne peut les suspendre dans la console, avec le connecteur ci-dessous. Le serveur relié doit être celui d'un panel de Cairn.

```go
Connector: sdk.Connector{
	Service:   func(ctx context.Context, c *sdk.Cairn, service string) (string, error) { /* statut lu à l'instant */ },
	Suspend:   func(ctx context.Context, c *sdk.Cairn, service string) error { /* donne l'ordre */ },
	Unsuspend: func(ctx context.Context, c *sdk.Cairn, service string) error { /* donne l'ordre */ },
},
```

Cairn donne l'ordre une fois, relit `Service`, puis vérifie le serveur. `sdk.Refused("raison")` veut dire que rien n'a été fait.

### Donner les factures et les paiements

Avec `payments:provide` en plus, Cairn te demande tes factures chaque fois qu'il lit la facturation (bouton « Importer », tâche `finance_sync`) :

```go
Invoices: func(ctx context.Context, c *sdk.Cairn, p protocol.InvoicesParams) (*protocol.Invoices, error) {
	/* p.Status : protocol.InvoicesPaid (payées et remboursées) ou InvoicesOpen (à payer) ; p.Page commence à 1 */
	return &protocol.Invoices{Invoices: []protocol.Invoice{{ID: "42", Reference: "F-2026-42", CustomerID: "7", Services: []string{"10"},
		AmountCents: 1250, Currency: "EUR", Status: "paid", PaidAt: at, Method: "Carte"}}, More: false}, nil
},
```

- Une facture payée s'inscrit une seule fois dans le livre des recettes, sous son `ID`, et n'y change plus : le livre ne s'efface pas. Garde les mêmes `ID` pour toujours. Un `ID` qui change inscrit le paiement une deuxième fois.
- `refunded` veut dire remboursée en entier, avec `RefundedAt` : Cairn inscrit la recette puis son remboursement. Un remboursement partiel se note à la main dans Cairn.
- Pour une facture à payer (`open`), `AmountCents` est ce qui reste à payer. Laisse de côté les brouillons et les factures annulées.
- `CustomerID` et `Services` reprennent les `ID` de `Collect`. Un ancien client peut ne plus y être : donne alors son nom dans `Customer`.
- En euros seulement. Une seule facture fausse (autre monnaie, date absente ou future, `ID` en double) fait refuser toute la lecture : rien n'est inscrit.
- 20 000 factures payées et autant à payer, une minute par page, 1 Mo par message : rends plusieurs pages, toujours dans le même ordre. Une facture ajoutée pendant la lecture ne doit pas en décaler une autre.
- Seul `cairn web` lance les extensions : `cairn finance sync` ne lit pas ces factures.
- N'apporte pas une facturation que Cairn lit déjà (ClientXCMS, WHMCS) : ses paiements seraient comptés deux fois.

### Changer un enregistrement DNS

Après un transfert, une personne peut faire mener les domaines d'un serveur vers le nouveau. Pour ceux que tu apportes :

```go
SetRecord: func(ctx context.Context, c *sdk.Cairn, p protocol.RecordParams) error {
	/* fait mener p.Record de p.Zone à p.To.Value, et rien d'autre */
},
```

- `p.Record` est l'`ID` donné par `Collect`, `p.Zone` le nom du domaine. `p.To.Port` ne sert que pour `SRV`.
- Cairn relit ta liste avant : si l'enregistrement ne mène plus à `p.From`, il ne te demande rien. Il la relit après : sans la nouvelle valeur, il dit que le changement n'est pas confirmé.

## Agir sur les serveurs apportés

Avec un `Connector`, les serveurs de `Collect` se comportent dans Cairn comme ceux d'un panel : courbes, redémarrage par l'équipe ou par leur client, sauvegardes en libre-service.

```go
Connector: sdk.Connector{
	State: func(ctx context.Context, c *sdk.Cairn, server string) (*protocol.ServerState, error) {
		return &protocol.ServerState{Power: "running", UptimeSeconds: 3600, Backups: []string{"b1"}}, nil
	},
	Restart: func(ctx context.Context, c *sdk.Cairn, server string) error { /* donne l'ordre */ },
	Backup:  func(ctx context.Context, c *sdk.Cairn, server, name string) (string, error) { /* attend la fin, rend son ID */ },
	Restore: func(ctx context.Context, c *sdk.Cairn, server, backup string) error { /* attend la fin */ },
	Link:    func(ctx context.Context, c *sdk.Cairn, server, backup string) (string, error) { /* adresse pour 5 min au moins */ },
	Usage:   func(ctx context.Context, c *sdk.Cairn) ([]protocol.Usage, error) { /* tous les serveurs d'un coup */ },
},
```

- `server` et `backup` sont les identifiants donnés par `Collect`. Toutes ces permissions demandent `inventory:provide`, et `servers:backups` demande aussi `inventory:provide-backups`.
- Cairn décide et vérifie, ton extension transmet. Il réserve le serveur, écrit l'intention au journal d'audit, donne l'ordre une seule fois, puis relit `State`. Un redémarrage n'est annoncé réussi que si `UptimeSeconds` est reparti de plus bas et que le serveur reste allumé : ne rends jamais une valeur gardée en mémoire.
- `sdk.Refused("raison")` veut dire que rien n'a été fait. Toute autre erreur laisse un doute, et Cairn le dit à la personne.
- `State` : `Busy` empêche toute action (installation, restauration). `Backups` liste celles qu'on peut restaurer maintenant, `BackupsLeft` combien il en reste (absent : pas de limite).
- Après une restauration, laisse le serveur arrêté ou allumé : Cairn le redémarre s'il tournait avant.
- L'adresse de `Link` va au client : son hôte doit être une permission `network:...` ou un réglage `url` de l'extension, sinon Cairn la refuse. Elle doit marcher sans autre identification.
- `Usage` : `CPU` de 0 à 1, `NetIn` et `NetOut` en octets depuis le démarrage. Laisse vide ce que ton système ne dit pas. `UptimeSeconds` (depuis quand il tourne) et `Off` (arrêté) font compter ses arrêts.
- Côté client, rien ne s'ouvre tant que l'administrateur n'a pas coché ces actions dans l'[espace client](PORTAL.md#redémarrer-un-serveur).
- Une suspension passe par la facturation : elle ne concerne pas ces serveurs.

### Copier un serveur apporté

Avec `servers:files`, ces serveurs se choisissent dans **Serveurs des clients › Transferts**, au départ comme à l'arrivée : copie, import, export, retour en arrière. L'autre serveur peut être celui d'un panel de Cairn.

```go
OpenBackup:   func(ctx context.Context, c *sdk.Cairn, server, backup string) (io.ReadCloser, error) { /* la sauvegarde, en tar.gz */ },
Unpack:       func(ctx context.Context, c *sdk.Cairn, server string, size int64, r io.Reader) error { /* écrit ce tar.gz dans le serveur */ },
DeleteBackup: func(ctx context.Context, c *sdk.Cairn, server, backup string) error { /* une sauvegarde de travail */ },
```

- Il faut aussi `State`, `Backup` et `Restore`. Cairn sauvegarde les deux serveurs, envoie ce qui diffère, puis relit tout et compare l'empreinte de chaque fichier.
- `OpenBackup` : les chemins partent de la racine du serveur. Lis au fur et à mesure, sans tout garder en mémoire ; `ctx` s'arrête quand Cairn a fini ou abandonne.
- `Unpack` remplace les fichiers de même nom et laisse les autres. Refuse un chemin qui sort du serveur. Il peut être appelé plusieurs fois par copie. Une erreur de `r` veut dire que l'archive n'est pas entière.
- `Restore` remet le serveur exactement comme il était, sans ce qui a été ajouté depuis, et le laisse arrêté : c'est lui qui fait le retour en arrière.
- Dans `State`, donne `DiskUsed` et `DiskTotal`, et `MaxUpload` si ton système limite la taille d'une archive reçue. `Databases` compte les bases qui ne suivront pas.
- Les fichiers passent par les messages, en morceaux de 512 Kio : l'extension n'a besoin d'aucun accès de plus. Dans un autre langage que Go, voir les messages `files.*` de [`protocol.go`](../sdk/protocol/protocol.go).
- Pas pris en charge : bases de données, variables de démarrage, tâches planifiées, création d'un serveur.

Modèle à copier : [`examples/cairn-extension-docker`](../examples/cairn-extension-docker/main.go), pour les conteneurs d'une machine Docker (mesures et redémarrage).

## Ranger ses pages en onglets

```json
"pages": [
  { "path": "commandes", "label": "Commandes" },
  { "path": "historique", "label": "Historique", "under": "/" },
  { "path": "commandes/anciennes", "label": "Anciennes", "under": "commandes" }
]
```

- Avec `under`, une page n'est plus une entrée du menu : Cairn l'affiche en onglet de celle qu'il nomme, `/` pour la page principale. La même chose marche dans `portal_pages`.
- Un seul niveau, six onglets au plus par page. Ils ne comptent pas dans les six entrées du menu.
- Un onglet demande aussi le droit de la page qui le porte. Cairn dessine les onglets : n'ajoute pas de bloc `tabs` pour les mêmes pages.

## Blocs dans les fiches et chez les clients

```json
"widgets": [{ "name": "voisins", "label": "Sur la même machine", "on": "server" }],
"portal_widget": "Vos échéances"
```

- `on` vaut `dashboard`, `server`, `service` ou `customer` : six blocs au plus, avec un `right` si besoin. `server` demande `inventory:infra` ; `service` et `customer` demandent `inventory:customers`.
- Cairn appelle `Widget` avec `p.Widget`, le nom du bloc (vide pour celui de `ui.widget`), et `p.Target`, la référence de la fiche ouverte. Réponds en moins de 2 secondes, sinon la fiche s'affiche sans ton bloc.
- `portal_widget` met un bloc sur l'accueil de l'espace client. `PortalWidget` le prépare comme `Portal` : à l'avance, dans un programme qui ne connaît que ce client. Il demande `ui.portal`. Le voient ceux qui voient la première page.
- Pas de formulaire dans un bloc : mets un lien vers une page.
- Un Cairn qui ne connaît pas ces champs refuse d'installer l'extension : indique la version voulue dans `compatibility.cairn`.

## Les droits de l'équipe

Une extension peut réserver une page ou un formulaire. Elle nomme ses droits dans `rights` ; un administrateur coche, sur la page de l'extension, les rôles qui ont chacun.

```go
{Type: "form", Form: &protocol.Form{Name: "clear", Right: "clear_notes", Button: "Tout effacer", Fields: ...}}
```

- Au départ, seuls les administrateurs ont ces droits. Un changement s'applique sans redémarrer l'extension.
- Cairn retire la page (`ui.pages[].right`, avec ce qui est en dessous) ou le formulaire à qui n'a pas le droit, et refuse ce qu'il enverrait quand même.
- `p.Rights` liste les droits de la personne, dans `Page`, `Widget` et `Form` : `p.Has("clear_notes")`. Sers-t'en pour ne pas écrire dans un texte ou un tableau ce qui est réservé.
- Un droit ne vaut que dans l'extension. Il faut toujours pouvoir lire dans Cairn ce que l'extension lit. L'API n'a pas ces droits : n'y rends rien de réservé.

## Parler à une autre extension

```go
err := c.Publish(ctx, "order.paid", map[string]int{"total": 12})
```

`order.paid` est dans `publishes`. L'autre extension met `"org.exemple.boutique:order.paid"` dans ses `events` et le reçoit par `Event`, avec les mêmes règles que les autres événements ([EVENTS.md](EVENTS.md)).

- Une extension qui peut lire moins de choses que l'expéditrice ne reçoit rien, et son journal le dit : un message ne doit pas porter ce qui lui a été refusé.
- 64 Kio par message. L'expéditrice ne sait pas qui a reçu.
- Une réponse sans erreur veut dire que le message est enregistré : il survit à un arrêt. Avec `PublishOnce(ctx, "order.paid", "commande-42", data)`, le même identifiant renvoyé dans les sept jours n'arrive qu'une fois.

## La page d'un client

Avec `portal:page` et `ui.portal`, l'extension a une page dans l'[espace client](PORTAL.md#pages-ajoutées-par-des-extensions).
Pour qu'aucune donnée ne passe d'un client à l'autre, Cairn lance ton programme **une fois par client**, à part de celui qui tourne tout le temps :

```go
Portal: func(ctx context.Context, c *sdk.Cairn, p protocol.PortalParams) (*protocol.View, error) {
	return &protocol.View{Title: "Vos services", Blocks: []protocol.Block{
		{Type: "text", Text: fmt.Sprintf("%d services", len(p.Customer.Services))},
	}}, nil
},
```

- `p.Customer` contient la référence et le nom du client, puis ses services : nom, formule, état, échéance, serveur, adresses publiques, noms de
  domaine, sauvegardes. C'est tout ce que tu reçois. La première adresse est la principale. `Names` dit comment chaque nom mène au
  service : `Direct`, `Web` (par un relais web : un jeu n'y passe pas) et le port de ses enregistrements SRV.
- `Ports` donne tous les ports de son serveur, le principal d'abord, si personne d'autre n'a de service dessus.
- `Backups` donne les 50 sauvegardes les plus récentes de chaque service, moins pour un client qui a plus de 20 services : date, taille, en cours, en
  échec, protégée. `LastBackup` est la dernière réussie. Réussie ne veut pas dire vérifiée : seul `Verified` à `ok` dit que son système l'a contrôlée, et peu
  le font. Ne promets pas une restauration sur la seule foi de la liste.
- Seuls marchent les réglages (`c.Config`) et `c.Fetch`, si une permission `network:...` est approuvée. Inventaire, stockage (sans `portal:form`), anomalies et alertes
  répondent « permission absente », même si ton extension les a ailleurs.
- `Start` et `Stop` n'y sont pas appelées. Sans le kit, `initialize` porte alors `"portal": true`, puis vient la méthode `portal`.
- **Plusieurs pages** : `"portal_pages": [{"path": "commandes", "label": "Commandes"}]` dans `ui`, six au plus, sous la première dans le menu. `Portal` est
  appelée pour chacune avec `p.Path`, vide pour la première. Toutes sont préparées et gardées ensemble, 8 Mio en tout : si l'une échoue, aucune n'est changée.
- Les blocs sont ceux des autres pages, sauf `job` et les liens de tableau. `links` et `tabs` ne mènent qu'aux pages du manifeste, ou à la première avec un chemin vide. `links` mène aussi [aux pages de l'espace client](#mener-à-une-page-de-lespace-client).
- Si tu interroges ton propre service, c'est à lui de ne répondre que pour `p.Customer.Ref`.

### Un formulaire pour tes clients

Avec `portal:form`, la page du client peut contenir des blocs `form`, comme [dans la console](#les-formulaires). La réponse arrive dans un programme
lancé pour ce client seul :

```go
PortalForm: func(ctx context.Context, c *sdk.Cairn, p protocol.PortalFormParams) (*protocol.FormResult, error) {
	return &protocol.FormResult{Message: "C'est noté."}, c.Set(ctx, "choix", p.Values["choix"])
},
```

- **Le stockage** y marche, mais ne montre que les clés de ce client : 50 clés de 64 octets, 16 Kio par valeur. `Portal` les relit pour dessiner la page.
  Ton programme principal voit la même valeur sous `protocol.CustomerKey(ref, "choix")` ; s'il la change, la page est refaite en quelques secondes. Passe toujours par cette fonction, sans écrire la clé à la main : le « / » d'une référence y est codé.
  L'extension a alors 50 Mio en tout, au lieu de 10.
- **Pour prévenir ton programme principal**, mets `portal.form` dans `events` : il reçoit `customer`, `form` et `path`, puis lit le stockage. Lui seul peut
  prévenir l'équipe ou lancer un travail sans demander. Pour un redémarrage, le formulaire peut [le proposer lui-même](#pour-un-client). Vérifie ce qu'il lit : un client l'a écrit.
- **Une seule fois** : un envoi n'est jamais rejoué. Si ton programme s'arrête en route, le client lit de vérifier la page avant de recommencer.
- `p.Path` dit sur quelle page est le formulaire. Les pages sont refaites juste après, sauf si tu réponds avec `Errors`. `Path` n'a pas d'effet, et `Right` est refusé : les droits de l'équipe ne valent pas pour un client.
- Réponds vite : au bout de 8 secondes, le client voit « en cours de traitement » et actualise la page.
- Trois envois en attente au plus par client, dix à la suite, puis un toutes les 30 secondes. Seul le titulaire peut envoyer, sauf si tu ouvres tes pages [aux collaborateurs](#ouvrir-la-page-aux-collaborateurs).

### Ouvrir la page aux collaborateurs

Sans rien faire, seul le titulaire voit tes pages. Avec `"portal_shared": true` dans `ui`, il peut donner à un collaborateur deux droits séparés : voir
les pages de ton extension, et envoyer ses formulaires. Personne ne les a d'office.

- Seul un collaborateur qui a accès à **tous les services** peut les recevoir : tes pages parlent du client entier.
- Garde une page pour le titulaire avec `"owner_only": true` dans `portal_pages`. La page principale, elle, se partage toujours.
- **Une page partagée est la même pour tous.** N'y mets pas ce que seul le titulaire doit lire, par exemple une clé : c'est le rôle d'une page `owner_only`.
- Dans `PortalForm`, `p.Collaborator` dit que ce n'est pas le titulaire qui envoie, et `p.Sections` donne ses autres droits dans l'espace client, comme
  `restart` ou `backups.restore`. Vérifie-les avant de faire ce que l'espace client lui refuserait. Cairn vérifie déjà `restart` pour `server.restart` et `backups.create` pour `server.backup`.
- La réponse à un envoi n'est montrée qu'à celui qui a envoyé, et au titulaire. L'événement `portal.form` porte aussi `collaborator`.

### Mener à une page de l'espace client

```go
{Type: "links", Links: []protocol.Link{
	{Label: "Mes demandes", Portal: protocol.PlaceRequests},
	{Label: "Ce serveur", Portal: protocol.PlaceServices, Service: p.Customer.Services[0].ID},
}}
```

`Portal` vaut `home`, `services`, `statistics`, `backups`, `protections`, `incidents`, `tickets`, `members`, `requests`, `handovers`, `history`,
`notifications` ou `account`. `Service` ne va qu'avec `services`. Cairn cache le lien à qui ne peut pas ouvrir la page, par exemple si l'hébergeur ne l'a pas permise :
ne compte pas dessus pour la suite de ta page. Ces liens ne marchent pas dans la console.

### Demander la copie d'un ancien serveur

Pour copier un serveur d'un autre hébergeur, Cairn a besoin d'une clé ou d'un mot de passe. **Ton extension ne doit jamais les demander.** Avec `portal:requests`,
place dans une page le formulaire de Cairn, celui de « Mes demandes » :

```go
{Type: protocol.BlockTransferRequest, Service: p.Customer.Services[0].ID}
```

- `Service` est celui qui reçoit la copie : le client voit son nom et ne le change pas. Un seul bloc par page, pas dans `portal_widget` ni dans la console.
- Cairn dessine le formulaire, le reçoit et le chiffre. Tu ne reçois rien, pas même l'adresse. Une demande en attente pour ce service remplace le formulaire par un message.
- Avec `transfers:read`, ton programme principal voit la demande dans `Transfers().Requests`, avec le même `PortalService`. C'est l'équipe qui lance la copie.
- Seul le titulaire voit ce bloc, si l'hébergeur laisse ses clients demander un import et si le service a un serveur. Sinon il manque, sans erreur : écris une page qui se comprend sans lui.
- Les limites de « Mes demandes » valent aussi ici : trois demandes en attente et dix par jour pour un client, l'accès effacé après 14 jours au plus.

### Ports et adresses privées

`p.Customer` ne contient que des adresses publiques. Avec `portal:private-addresses`, chaque service porte aussi `Private`, ses adresses privées avec leur port, par exemple
pour le fichier d'un proxy de jeu. Rien n'arrive tant que l'administrateur n'a pas écrit, dans la page de l'extension, les plages permises : dis-le dans ta page quand `Private` est vide.
Un serveur partagé avec un autre client n'en donne aucune.

### Tester une connexion

Avec `servers:probe`, Cairn pose la question à ta place, comme une liste de serveurs le ferait :

```go
got, err := c.Probe(ctx, protocol.ProbeParams{Target: service.ID, Port: 25565, Protocol: protocol.ProbeMinecraft})
```

- Dans `PortalForm`, `Target` est le `ID` d'un service de ce client, avec `portal:form` en plus. Le serveur doit être à lui seul. Dans le programme principal, c'est un `Server.Ref`, avec `inventory:infra`.
- Tu nommes un port de ce serveur, jamais une adresse. `Port` vide : le principal. `Protocol` vaut `minecraft` (aussi pour Velocity ou BungeeCord), `bedrock`, `source`, `fivem` ou `tcp`, qui ouvre seulement une connexion.
- `Up` dit s'il a répondu, avec le délai et le nombre de joueurs. Sinon `Why` vaut `refused`, `timeout`, `unreachable` ou `answer` (quelque chose répond, mais pas dans ce protocole).
- **Cairn regarde depuis sa propre machine.** Un pare-feu ou une protection peut répondre autre chose à un joueur : écris « répond depuis nos serveurs », pas « tout marche ».
- La réponse vient en 3 secondes au plus. Garde-la avec `c.Set` pour la montrer dans la page. Dessiner une page ne peut rien tester.
- Six essais à la suite par client, puis un toutes les 10 secondes ; 30, puis un par seconde, pour le programme principal (`CodeRateLimited`).
- Un serveur apporté par une extension répond `CodeNotFound`, et la démonstration `CodeUnavailable`.

### Relier deux serveurs

Sur un node que Cairn [sépare](NETGUARD.md), aucun serveur n'en joint un autre par le réseau interne. Avec `servers:link`, ton extension demande une exception,
par exemple d'un proxy vers un serveur de jeu :

```go
got, err := c.Link(ctx, protocol.LinkParams{From: proxy.ID, To: lobby.ID, Port: 25565})
```

- Dans `PortalForm`, `From` et `To` sont les `ID` de deux services de ce client, avec `portal:form` en plus. Dans le programme principal, ce sont des `Server.Ref`, avec `inventory:infra`.
- **Cairn vérifie, pas toi** : les deux serveurs doivent être avec certitude au même client et sur le même node. Il le revérifie tout le temps et ferme le lien quand ce n'est plus vrai.
- `State` vaut `open` (le node sépare et laisse passer ce lien), `free` (le node ne sépare rien : tout le monde se joint, dis-le) ou `closed`. `Why` vaut alors `gone`, `machine` (pas le même node) ou
  `owner`, et une nouvelle demande n'est pas gardée.
- Un lien n'ouvre qu'un sens et un port, celui de l'intérieur du conteneur. Chez Pterodactyl et Pelican, c'est le port de l'allocation. Le node l'applique en une minute au plus.
- Demander deux fois ne change rien. `Remove: true` retire. `Links` liste les tiens, et dans la page d'un client ceux entre ses services, même en la dessinant.
- Un client peut en avoir 100, une extension 5 000 (`CodeQuota`). Au-delà de 50 demandes à la suite pour un client : `CodeRateLimited`.
- Désactiver l'extension garde ses liens, pour qu'une mise à jour ne coupe aucun jeu. La révoquer, lui retirer la permission ou la désinstaller les ferme.
- La démonstration et l'essai (`cairn-build`) répondent `CodeUnavailable`.

### Prévenir un client

Avec `portal:notify`, ton programme principal ajoute une ligne à « Mes notifications » d'un client :

```go
new, err := c.Notify(ctx, protocol.CustomerNotice{
	Customer: ref, Key: "copie-42-finie", Tone: "ok",
	Title: map[string]string{"fr": "Copie terminée", "en": "Copy finished"},
	Body:  map[string]string{"fr": "Vérifie ton serveur.", "en": "Check your server."},
})
```

- **Tu ne choisis ni l'adresse ni le canal.** L'espace client envoie l'e-mail si ce client l'a coché, et la notification sur son téléphone s'il les a activées
  et n'a pas décoché ce sujet. Ne promets donc pas qu'un message est parti : `Notify` dit seulement que la ligne est enregistrée.
- `Key` nomme ce qui s'est passé : la même clé pour le même client n'est dite qu'une fois, et `new` vaut alors `false`. Appelle donc `Notify` sans crainte après un redémarrage.
- `Service`, le `ID` d'un service de ce client, rattache la ligne à ce service : elle disparaît avec lui. `Link` mène à une de tes pages ou à une page de l'espace client, sans `Label`.
  Sans lui, la ligne mène au service, ou à ta première page.
- Un collaborateur ne la reçoit que s'il peut ouvrir ce à quoi elle mène.
- 120 caractères pour le titre, 500 pour le texte, texte simple. Une seule langue suffit : elle sert alors pour les deux. Pas de secret : le texte part par e-mail.
- 20 par jour et par client, 600 par heure en tout (`CodeRateLimited`). Un client sans accès à l'espace client répond `CodeNotFound` ; un espace fermé, `CodeUnavailable`.
- Une ligne reste 30 jours. Désactiver ou révoquer l'extension les retire toutes.
- `Notify` est refusé dans `Portal` et `PortalForm` : le client est déjà devant sa page.

`portal_shared`, `owner_only`, `portal:notify`, `servers:probe`, `servers:link`, `portal:private-addresses`, le bloc `code` et les liens `Portal` sont inconnus de la v0.1.0, et `portal:requests` de la v0.2.0-beta.1. Indique dans `compatibility.cairn` une version qui les a.

## Proposer une action

Ton extension n'agit jamais elle-même. Avec `actions:propose`, elle demande. Une personne décide dans la page « Demandes à approuver », sauf si un
administrateur a permis cette action d'avance :

```go
p, err := c.Propose(ctx, protocol.ProposeParams{Action: protocol.ActionRestart, Target: server.Ref, Reason: "Ne répond plus depuis 10 minutes."})
```

| Action | Cible | Permission de lecture nécessaire en plus |
|---|---|---|
| `service.suspend`, `service.unsuspend` | `Service.Ref` | `inventory:customers` |
| `server.restart` | `Server.Ref` | `inventory:infra` |
| `server.backup` | `Server.Ref` | `inventory:infra` |
| `job.run` | nom d'un [travail](#les-travaux-longs) de ton manifeste, avec `Key` et `Args` | `jobs:run` |

- La personne voit ton motif (500 caractères au plus), relit le plan et confirme comme pour toute action de Cairn, avec ses propres droits.
- `c.Proposals(ctx)` donne l'état de tes demandes : `open`, `running`, `refused`, `done`, `unknown`, `failed` ou `expired`. `unknown` : l'ordre est parti, mais le serveur n'est pas revenu ou s'est arrêté juste après ; ne l'annonce pas comme réussi. Rien ne dit qui a décidé. Pour `job.run`, `done` veut dire lancé.
- La même demande, encore ouverte ou refusée depuis moins de 24 heures, rend l'ancienne. 20 demandes ouvertes au plus ; chacune se ferme après 7 jours.
- Si l'extension est désactivée ou révoquée, ses demandes ne peuvent plus être approuvées.
- `server.backup` crée une sauvegarde de plus, gardée par le panel du serveur, dans sa limite. Cairn n'en supprime aucune. Une fois `done`, `Proposal.Backup` est
  son identifiant dans le panel, la fin de `Backup.Ref` au prochain inventaire. Sinon `Problem` dit pourquoi rien n'a été fait : `full` (le serveur a toutes celles
  que son panel permet), `busy` (suspendu, déjà occupé, ou trop de sauvegardes à la suite pour son panel, souvent deux en dix minutes : réessaie plus tard), `unsupported`, ou rien quand il n'y a pas de raison simple. Elle peut rester
  `running` pendant des heures.
- `job.run` sert à faire approuver ce que ton extension fait elle-même ailleurs, par exemple une remise à zéro. La personne voit `Args` : pas de secret dedans.

### Sans approbation

Dans la page de l'extension, un administrateur peut permettre d'avance `server.restart`, `server.backup` et `job.run`, avec un nombre par heure (10 au départ, 60 au plus).
Ton code ne change pas : `Propose` répond alors `running` au lieu de `open`. Au-delà du nombre, la demande attend une personne. La même cible ne passe
qu'une fois en cinq minutes (`CodeRateLimited`). Une suspension ou une réactivation attend toujours une personne.

### Pour un client

Dans `PortalForm`, `Propose` marche aussi, avec `portal:form` et `actions:propose` : `Target` est alors le `ID` d'un service de `p.Customer`, et seuls
`server.restart`, `server.backup` et `job.run` sont possibles. Cairn vérifie que le serveur est bien à ce client et à lui seul. Trois demandes en attente au plus par client.
Dans `Portal`, `c.Proposals` donne ce que ce client a demandé ; la page est refaite quand le résultat arrive. Dessiner une page ne peut rien demander.
L'extension d'exemple montre un bouton de redémarrage complet.

**Ce qu'un client a programmé** se demande plus tard, depuis ton programme principal. Donne `Customer`, la référence reçue dans le formulaire, et l'`ID` du service :

```go
c.Propose(ctx, protocol.ProposeParams{Action: protocol.ActionBackup, Customer: ref, Target: service, Reason: "Sauvegarde du jour."})
```

Il faut `portal:form`, pas `inventory:infra`. Les contrôles sont ceux du formulaire : le service doit être à ce client, et le serveur à lui seul.
Au-delà du nombre par heure, la demande attend une personne : étale ce que tu lances.

**Garder un nombre de sauvegardes** : avec `Keep: 7`, Cairn supprime ensuite les plus anciennes que ton extension a fait faire pour ce serveur et ce client,
et en laisse sept, la nouvelle comprise. C'est définitif, donc rien ne se supprime tant qu'un administrateur n'a pas coché cette permission dans la page de
l'extension : `Proposal.Keep` vaut alors 0. Quand le panel n'a plus de place, la plus ancienne part avant, si le nombre est déjà atteint.

- Jamais supprimées : celles que quelqu'un d'autre a faites, celles qui sont protégées, et la dernière réussie du serveur.
- Cairn retient pendant 90 jours lesquelles sont à toi. Une plus ancienne reste, et compte dans la limite du panel.
- Dis-le à ton client avant qu'il programme, et montre-lui comment protéger une sauvegarde.
- Pterodactyl et Pelican seulement : pour les autres systèmes, la sauvegarde se fait et rien n'est supprimé.

## Suivre les transferts

Avec `transfers:read`, `c.Transfers(ctx)` donne les 200 derniers [transferts de serveurs](TRANSFERTS.md) et les 200 dernières demandes des clients, les plus récents d'abord :

```go
all, err := c.Transfers(ctx)
for _, t := range all.Transfers {
	if t.State == protocol.TransferCopying && t.Total > 0 {
		c.Logf("%s : %d sur %d, encore %d s", t.Step, t.Done, t.Total, t.Remaining)
	}
}
```

- `State` : `waiting`, `copying`, `stopped`, `ready`, `returning`, `kept` ou `returned`. `ready` veut dire copié et vérifié : une personne doit encore garder la copie ou revenir en arrière. `stopped` : une personne doit regarder.
- `Step` est l'étape en cours, ou celle qui a échoué. `Done` et `Total` ne valent que pour elle : des mégaoctets pour `copy`, des lignes pour `databases` et `postgres`. D'autres étapes peuvent apparaître. `Remaining` est une estimation, 0 quand Cairn ne sait pas.
- `PortalService` est le même service que `Service`, sous l'identifiant que reçoivent les pages du client (`PortalService.ID`) : compare-le à ce que ta page a enregistré.
- `Request` relie un transfert à la demande du client, dans `Requests`.
- `Server` n'est rempli qu'avec `inventory:infra`. `Service` et `Customer` ne le sont qu'avec `inventory:customers`. `Service` reste vide si le lien avec le serveur n'est pas sûr.
- Jamais donnés : l'adresse de l'ancien hébergeur, une clé, le nom d'une base, un message d'erreur, ou qui a lancé la copie.
- Aucun événement ne prévient d'un changement : relis la liste dans une tâche, une fois par minute au plus.
- Le programme lancé pour un client ne peut pas l'appeler. Ton programme principal choisit ce que ce client peut voir, puis l'écrit dans ses données.

Rien ne permet de lancer, garder ou annuler un transfert : cela reste dans la page Transferts de Cairn.

## Garder des données

`c.Set(ctx, "clé", valeur)`, `c.Get`, `c.Delete`, `c.Keys(ctx, "préfixe")`. En JSON, 64 Kio par valeur, 10 Mio en tout, visibles de cette extension seule.
Le disque est en lecture seule, limité au dossier de l'extension.

Si une nouvelle version change la forme des données, convertis-les dans `Start`. Cairn en a fait une copie juste avant,
et la remet si l'essai échoue. Garde un numéro : `c.Set(ctx, "schema", 2)`.

## Parler à l'extérieur

L'extension n'a pas de réseau. `c.Fetch` demande à Cairn de faire la requête, vers :

- un nom approuvé par `network:...`, en HTTPS, port 443, adresse publique ;
- l'adresse exacte (protocole, nom, port) que l'administrateur a mise dans un réglage de type `url`, même sur son réseau local.

Corps de 512 Kio au plus, 20 s, redirections non suivies.

## Réglages et secrets

`c.Config("clé")`. Un changement relance l'extension. Un `secret` est chiffré en base et ne se relit jamais dans la console.
N'écris pas un secret dans le journal, une page ou une erreur.

## Journal

`c.Logf(...)` ou la sortie d'erreur. La sortie standard sert au dialogue ; le SDK détourne `fmt.Println` vers le journal.

## Essayer

```sh
cairn extensions try dist                      # un dossier, ou une archive
cairn extensions try dist -page "notes?tri=nom" -set limite=5 -lang en
cairn extensions try dist -page notes -form add -value "text=Bonjour"    # envoie un formulaire, puis montre la page suivante
cairn extensions try dist -job import -args '{"annee": 2026}'            # lance un travail long jusqu'à sa fin
cairn extensions try dist -api "summary?etat=ouvert"                     # pose une question à son API
```

`try` la lance dans la même isolation que Cairn, avec les permissions de son manifeste et un hébergeur inventé : trois serveurs, deux clients. Il demande chaque page, le bloc du
tableau de bord, les pages du premier client, les données apportées et chaque tâche, montre le résultat en texte, puis le journal. Un essai en échec donne un code de sortie différent de 0 : utile dans une CI.
Rien n'est gardé, aucune alerte ne part, `c.Info.Demo` est vrai. Seules les requêtes de `c.Fetch` sont réelles : donne-lui l'adresse d'un système de test.

- Il ne demande ni `cairn.json` ni MongoDB. Un réglage secret se donne avec `-secret clé`, sur l'entrée standard.
- Un champ que tu ne remplis pas garde ce que la page y écrit. Cairn vérifie les valeurs comme dans la console, puis ton extension. Un travail lancé par le formulaire est suivi jusqu'à sa fin.
- Il n'essaie pas les événements, les webhooks, les formulaires des clients ni le connecteur.
- Sous Linux, lance-le avec un compte ordinaire, pas en root. Là où Cairn ne sait pas isoler, `-allow-unconfined` lance quand même un programme qui est le tien.

`sdk.Serve` fait tourner l'extension sur deux flux au choix, pour un test Go. Pour la voir dans une vraie page et essayer le reste, `start.bat demo` ou
`CAIRN_WEB_DEMO=127.0.0.1:8099 go test ./internal/web -run TestDemoServe -timeout 0` ouvre une console aux données fictives, où tu peux installer ton archive.

## Publier

```sh
cairn extensions keygen ma-cle      # une fois ; garde ce fichier secret et sauvegarde-le
cairn extensions pack dist -key ma-cle
```

La clé n'a pas besoin d'être sur la machine qui compile. Fais l'archive sans clé, puis signe-la telle quelle, sur la machine qui garde la clé :

```sh
cairn extensions sign hello-1.0.0.tar.gz -key ma-cle
```

Mets l'archive et son `.sig` dans une version publiée (release) du dépôt GitHub, étiquetée `v1.0.0`. Une archive par plateforme est possible
si son nom finit par `-linux-amd64.tar.gz`. Une version `1.1.0-beta.1` ou `1.1.0-dev.1`, cochée « pre-release » sur GitHub, n'est proposée qu'à ceux qui ont choisi ce [canal](EXTENSIONS.md#canaux).
**Plusieurs extensions dans un dépôt** : donne à chacune son préfixe d'étiquette, terminé par `/`, par exemple `transfert/v1.0.0` et `sauvegarde/v0.3.1`. Chaque
version publiée ne contient que les archives d'une extension. Elle s'installe avec `proprietaire/depot@transfert/`, ou depuis un catalogue avec `tag_prefix`, puis se
met à jour dans son préfixe seulement. Installée depuis une archive, elle n'a pas de préfixe connu et suit la dernière version du dépôt, quelle qu'elle soit : installe-la depuis GitHub.
Publie aussi l'empreinte de ta clé dans le README du dépôt : c'est elle que l'administrateur compare.
Perdre la clé, ou en changer, c'est ne plus pouvoir mettre à jour : il faudra désinstaller, ce qui efface les réglages et les données de l'extension, puis réinstaller.

## Sans le SDK

Une ligne JSON par message, [JSON-RPC 2.0](https://www.jsonrpc.org/specification), 1 Mio au plus. Cairn écrit sur l'entrée standard, l'extension sur la sortie standard, et les deux posent des questions.
[`examples/hello-python`](../examples/hello-python/main.py) est complet en moins de cent lignes ; tous les messages sont dans [`sdk/protocol`](../sdk/protocol/protocol.go).

```
Cairn      {"jsonrpc":"2.0","id":1,"method":"initialize","params":{"api_version":"v1","token":"...","permissions":["inventory:infra"],"config":{}}}
extension  {"jsonrpc":"2.0","id":1,"result":{"api_version":"v1"}}
Cairn      {"jsonrpc":"2.0","id":2,"method":"page","params":{"path":"","query":{},"lang":"fr"}}
extension  {"jsonrpc":"2.0","id":1,"method":"inventory.list","params":{"kind":"servers","limit":200},"token":"..."}
Cairn      {"jsonrpc":"2.0","id":1,"result":{"collected_at":"...","total":2,"items":[...]}}
extension  {"jsonrpc":"2.0","id":2,"result":{"title":"Compteur","blocks":[{"type":"text","text":"2 serveurs"}]}}
```

- Chaque côté numérote ses propres questions. Chaque question de l'extension porte le `token` reçu dans `initialize`.
- À traiter : `initialize`, `health` (réponds `{"ok":true}`), `shutdown` (réponds puis quitte), et ce que le manifeste annonce : `event`, `task`, `job` (réponds à la fin du travail) et `job.stop`, `command`, `page`, `widget`, `api`, `portal`.
- À appeler : `inventory.list`, `sources.list`, `issues.list`, `transfers.list`, `storage.get`, `storage.set`, `storage.delete`, `storage.list`, `alerts.publish`, `jobs.start`, `jobs.progress`, `jobs.list`, `jobs.cancel`, `actions.propose`, `actions.list`, `events.publish`, `customers.notify`, `servers.probe`, `servers.link`, `servers.links`, `network.fetch`.
- Pour le reste, réponds l'erreur `-32601`.

| Code | Sens |
|---|---|
| -32001 | jeton absent, faux ou révoqué |
| -32002 | permission absente |
| -32003 | n'existe pas |
| -32004 | trop grand, ou quota atteint |
| -32005 | trop de demandes : attends |
| -32006 | Cairn ne peut pas répondre maintenant : réessaie |

## Ce qui est garanti

Dans `v1`, des champs, des événements et des types de blocs peuvent s'ajouter ; rien n'est renommé ni retiré. Ignore ce que tu ne connais pas.
Un changement incompatible s'appellera `v2`.
