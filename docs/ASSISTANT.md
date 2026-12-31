# Expliquer une panne avec une IA

La page **Expliquer une panne** (`/assistant`) aide à comprendre une panne, une anomalie ou un journal d'erreurs.
Une personne choisit de quoi il s'agit ou colle un journal ; un modèle d'IA propose des causes possibles et quoi vérifier.

- **Éteint par défaut.** Rien ne part de Cairn tant qu'un administrateur n'a pas choisi un service d'IA et accepté l'envoi.
- **Rien ne part sans relecture.** Cairn montre le texte exact, une fois masqué. Il n'est envoyé qu'après confirmation.
- **Aucune action sans toi.** Le modèle reçoit un texte et rend un texte. Il n'a accès ni à tes systèmes, ni à la base, ni à une commande.
  Il peut seulement choisir dans une courte liste préparée par Cairn selon tes droits : redémarrer ou copier ce serveur, être prévenu quand sa mémoire est pleine, suivre une procédure.
  « Préparer… » ouvre la page habituelle, où une personne vérifie et confirme. La suspension d'un client n'est jamais proposée.
- **Des hypothèses.** Un modèle peut se tromper avec assurance. La page le rappelle au-dessus de chaque réponse : vérifie avant d'agir.

## L'allumer

Réglages › Configuration › **Assistant IA** (administrateurs seulement).

| Service | Ce qu'il faut |
|---|---|
| Un modèle chez toi (Ollama, vLLM, LM Studio…) | son adresse au format OpenAI, jusqu'à `/v1` ; une clé si le serveur en demande une |
| Mistral | une clé et le nom d'un modèle |
| Claude (Anthropic) | une clé et le nom d'un modèle |
| OpenAI | une clé et le nom d'un modèle |

« Tester et enregistrer » envoie une phrase sans aucune donnée, puis n'enregistre que si le modèle répond. La clé est chiffrée comme les
autres secrets de la console, et doit être retapée si l'adresse change. « Éteindre » l'efface. Les services en ligne sont facturés par leur
fournisseur : le nombre de demandes par jour est limité pour toute l'équipe (50 au départ), et tu peux fixer un budget de jetons par mois.

Avec **Ollama** sur la machine de Cairn : `http://localhost:11434/v1`. Ailleurs, `https://` est obligatoire. Son contexte est petit par
défaut : augmente-le (`num_ctx`), sinon le début du texte est oublié sans message d'erreur. Ses modèles « cloud » ne tournent pas chez toi.

## Budget et consommation

Un jeton est un morceau de mot, l'unité que facturent les fournisseurs. Réglages › Configuration › Assistant IA › **Voir la consommation**
montre les jetons lus et écrits par le modèle ce mois-ci, par compte et par modèle, les mois d'avant et les 100 dernières demandes
(administrateurs seulement). Le test du réglage y compte aussi.

- **Budget par mois** (facultatif, dans le réglage de l'assistant) : Cairn prévient à 80 %, puis refuse toute demande dont le texte dépasserait
  ce qui reste. Il repart de zéro le premier du mois, à l'heure de Cairn.
- La longueur d'une réponse n'est pas connue d'avance : la dernière demande acceptée peut dépasser un peu le budget.
- Si le fournisseur ne donne pas le compte, ou si la demande est coupée, Cairn l'estime (un jeton pour trois caractères) et l'indique.
- Cairn ne connaît pas les prix, qui changent souvent. Pose aussi une limite de dépense chez ton fournisseur : c'est elle qui protège ta facture.

## Ce qui est envoyé

1. Ta question et le journal collé ou envoyé en fichier texte (1 Mo au plus). Un journal trop long garde son début et surtout sa fin.
2. Si tu choisis un objet : ce que Cairn en sait, dans la limite de **ton rôle** : état, serveur, machine, anomalies, erreur de lecture, arrêts sans demande, changements depuis la veille.
3. Depuis un ticket : sa conversation, sans les pièces jointes, et ce que Cairn sait des services concernés ([TICKETS.md](TICKETS.md#ce-que-cairn-sait-déjà)). Les noms des auteurs sont masqués.
4. Depuis un incident : son titre, ses dates, son effet, les machines, le nombre de clients touchés, sa chronologie avec les notes internes, et le bilan déjà écrit ([STATUS.md](STATUS.md#centre-dincidents)). Les noms des personnes de l'équipe qui ont écrit sont masqués.
5. Des consignes fixes, visibles sur la page.

Avant l'affichage, Cairn remplace ce qu'il reconnaît par des repères (`[ip-1]`, `[client-2]`, `[secret]`) :

- mots de passe, clés, jetons, cookies, clés privées, identifiants dans une adresse ;
- noms de clients, services, serveurs, machines et domaines de l'inventaire ;
- e-mails, adresses IP, domaines, téléphones, comptes bancaires, cartes, joueurs et messages de discussion.

Le même nom garde le même repère, et la réponse est affichée avec les vrais noms, sauf les secrets. **Ce masquage ne reconnaît pas tout** :
relis le texte, et ajoute les mots à masquer dans la case prévue.

## Ce que Cairn garde

La demande et la réponse restent en mémoire une heure au plus, visibles par la seule personne qui les a faites, et disparaissent si Cairn s'arrête.
Le journal d'audit note qui a demandé, quand, sur quel objet, à quel modèle et la taille du texte, jamais le texte.
Le journal de consommation garde les mêmes informations et les jetons pendant environ 13 mois (collection `ai_usage`), sans le texte non plus.
Le fournisseur, lui, applique ses propres règles de conservation : lis-les avant de le choisir.

## Qui peut s'en servir

La permission `assistant` : CEO, staff, technicien et administrateur. Le comptable et les anciens rôles ne l'ont pas.

## Pour les développeurs

- `internal/mask` : masquage. `mask.Secrets` ne retire que les secrets, `Mask.Text` retire aussi les données personnelles.
- `internal/assistant` : consignes, fournisseurs, lecture de la réponse. `internal/settings/assistant.go` : réglage `assistant`.
- `internal/web/assistant_usage.go` : budget et consommation ; toute nouvelle demande à un modèle doit passer par `startAIUse` et `endAIUse`.
- `internal/web/assistant.go` : pages. Une autre page peut y mener avec `/assistant?objet=<référence>` ou `/assistant?objet=source:<nom>`,
  si `explains .Viewer` est vrai.

## Limites

- Essayé avec Ollama et deux petits modèles, sur un processeur sans carte graphique : `gemma3:4b` remplit tous les champs en 45 secondes environ ; `qwen3:1.7b` en oublie, prends un modèle plus grand.
  Aucun service en ligne n'a encore été branché.
- Une demande à la fois par compte, sans suite de conversation.
- Un texte malveillant dans un journal peut influencer la réponse. Il ne peut rien déclencher, mais une commande proposée reste à relire.
