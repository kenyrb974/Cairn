---
name: cairn-security
description: Règles de sécurité de Cairn à appliquer pour tout changement touchant comptes, rôles, sessions, jetons, secrets, formulaires, données externes, TLS ou écriture vers un système. Sert aussi de liste de contrôle pour une revue.
---

# Sécurité de Cairn

## Mécanismes en place : réutilise-les

| Sujet | Code | Règle |
|---|---|---|
| Rôles et permissions | `internal/store/perms.go` | une seule table ; on vérifie une **permission**, jamais un nom de rôle |
| Lecture d'une page | `s.space(perm, h)` dans `internal/web/auth.go` | toute route de console ; tableau de bord, recherche et changements filtrent eux-mêmes leur contenu |
| Page ou formulaire d'action | `s.writer(perm, h)` | permission d'écriture, même origine, jeton CSRF, corps limité à 64 Ko |
| Envoi d'un fichier | `s.writerUpTo(limite, perm, h)` | mêmes contrôles, taille bornée |
| Secret saisi dans la console | `internal/secret/secret.go`, `internal/settings` | chiffré, jamais renvoyé au navigateur, à retaper si l'adresse change ; la clé (`CAIRN_SECRET_KEY` ou `cairn.key`) n'est jamais en base |
| API | `Scope` dans `internal/web/apispec.go` | lecture et écriture séparées |
| Mots de passe, sessions | `internal/store/users.go`, `internal/web/auth.go` | PBKDF2-SHA256 ; la session tombe si le mot de passe ou la 2FA change |
| Jetons d'API | `internal/store/tokens.go` | empreinte SHA-256 seulement, secret montré une fois |
| 2FA | `internal/web/twofactor.go`, `internal/totp` | un code n'est jamais accepté deux fois ; le secret est chiffré (`Server.AccountBox`, contexte `totp:<compte>`), un ancien en clair l'est au démarrage de `cairn web` |
| Sauvegarde de Cairn | `internal/selfbackup` | contient toutes les clés : toujours chiffrée, mot de passe stocké nulle part et choisi en retapant celui du compte ; ne restaure jamais sans demande |
| Connexion externe de l'équipe | `internal/web/external.go`, `internal/settings/signin.go` | remplace le mot de passe d'un compte déjà lié, rien d'autre : ni compte créé, ni rôle, ni 2FA sautée ; le mot de passe marche toujours |
| Texte envoyé à une IA | `internal/mask`, `internal/web/assistant.go` | masqué, montré, confirmé ; contexte selon les permissions ; jamais dans un journal ; aucun outil donné au modèle |
| Code d'un tiers | `internal/extension` | processus isolé, permissions approuvées, lecture seule ; détails : `cairn-extension-development` |
| Écriture externe | `action.Runner` | plan, confirmation, journal avant, action, relecture, journal après |

## Permissions : pièges

- `customers` montre clients et services, `finance` montre les montants. Une page ouverte au staff n'affiche aucun montant sans vérifier `finance`.
- `CanRead("billing")` exige `customers` **et** `finance` : n'utilise pas cet ancien nom dans une nouvelle page.
- `tickets` montre les messages des clients : ils ne sont ni enregistrés, ni mis dans l'inventaire, l'API, les extensions ou les journaux (`docs/TICKETS.md`).
- Un contenu partagé (recherche, tableau de bord, API) filtre chaque bloc selon la permission. Masquer le lien ne suffit pas.
- Ajoute chaque page et formulaire à `TestRolesOnEveryPage` dans `internal/web/roles_test.go`.
- Espace client : toute donnée passe par `Index.View` de `internal/tenant`, et l'accès est relu en base à chaque requête. Le service d'un autre client répond 404.
  N'y montre ni lien « probable », ni adresse privée, ni machine. Une adresse e-mail identique ne lie jamais un compte existant. `cairn.key` ne lui est jamais donnée :
  il a sa clé (`portal.key`) et son compte MongoDB réduit (`deploy/mongo-portal.js`, à adapter si une page lit une nouvelle collection).
- Le compte étroit de la console est dans `deploy/mongo-console.js` : ajoute-y toute nouvelle collection (un test le vérifie), jamais de droit de changement sur `audit` ni `ledger`.
- `/statut` peut être public : ni client, ni adresse interne, ni identifiant, ni auteur, ni dossier d'incident. `TestPublicStatusPageLeaksNothing` le vérifie.

## Écrire vers un système

- Si l'intention ne peut pas être inscrite au journal, **rien n'est fait**.
- Étapes du journal : `intent`, puis `done`, `failed` ou `unknown`. `unknown` demande une vérification humaine : ne relance pas l'action.
- Seul un lien sûr (`Link.Safe()`) permet d'agir.
- L'action directe sur le panel demande une seconde confirmation et la permission `infra:write`.
- Pas d'option pour sauter la confirmation. Un automatisme est en simulation par défaut, avec plafond et arrêt au premier échec.

## Secrets

- `cairn.json` nomme une variable d'environnement (`token_env`) et ne contient jamais la valeur. Dans une structure, un secret porte `json:"-"`.
- Aucun secret dans une erreur, un journal, une URL affichée ou une réponse. Le corps d'erreur d'un système externe peut en contenir :
  ne l'affiche pas tel quel.
- Compare les secrets avec `subtle.ConstantTimeCompare` et tire-les de `crypto/rand`.
- Avant un commit, relis `git diff --cached`. Un secret déjà poussé doit être **révoqué**, pas seulement effacé.

## Entrées

- Les données des sources (noms de clients, DNS) sont hostiles. Laisse `html/template` échapper ; pas de `template.HTML` sur une donnée externe.
- MongoDB : filtres `bson.D` avec des valeurs typées. Jamais de nom de champ, d'opérateur ou de document venu d'une requête.
- URL de source : `https` obligatoire hors machine locale. Une adresse saisie dans la console (permission `settings`) passe par `httpx.Dialer`,
  qui refuse les adresses de métadonnées, et par les messages neutres de `internal/settings/explain.go` : ne contourne ni l'un ni l'autre (SSRF).
- Nom que personne n'a choisi dans Cairn (DNS, réponse d'un registre) : `httpx.PublicDialer`, qui ne joint que des adresses publiques.
- Redirection d'une source : `internal/httpx` ne transmet jamais les identifiants à une autre adresse. Garde ce contrôle.
- Redirection de la console : chemin local seulement, avec `safeNext`.
- CSP `default-src 'none'` : `internal/web/assets/static/suggest.js` est le seul script, permis aux seuls comptes connectés (`cspSuggest`). Pas d'autre script, de style en ligne ni de ressource externe. N'élargis pas la CSP pour faire marcher une page.

## Limites connues

À ne pas présenter comme résolues, et à vérifier dans le code :

- le compte MongoDB de l'espace client peut lire les documents de tous les clients dans `portal_index` ; l'espace client n'en charge qu'un ;
- avec `-tls-proxy`, l'adresse du visiteur est la dernière de `X-Forwarded-For` ; sans cet en-tête, tous partagent la même limite d'essais ;
- les sessions sont en mémoire : un redémarrage déconnecte tout le monde ;
- sans aucun compte, la console est lisible sans connexion, depuis la machine de Cairn seulement, jamais à travers un proxy.

## Liste de contrôle

- [ ] Accès refusé testé : anonyme, mauvais rôle, jeton sans le droit, CSRF absent, autre origine.
- [ ] Opération sensible au journal, sans secret.
- [ ] Erreurs sans information confidentielle ; détail côté serveur seulement.
- [ ] Taille, délai et nombre d'éléments bornés.
- [ ] Moindre privilège, et documentation des droits à jour.

Faille trouvée : ne la décris pas dans une issue, un commit ou une pull request publics. Préviens la personne et passe par un avis de sécurité GitHub.
