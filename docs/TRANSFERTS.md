# Transférer un serveur

Copier les fichiers d'un serveur de jeu sur un autre, d'un node ou d'un panel à l'autre, sans jamais modifier le serveur de départ.
Dans la console : **Technique › Transferts**, ou « Copier sur un autre serveur » sur la fiche d'un serveur. Il faut le droit d'agir sur l'infrastructure.

## Avant

- Crée le serveur de destination sur son panel, avec le même type de jeu et la même version. Laisse-le **éteint**.
- Ajoute la **clé client** d'un administrateur dans la configuration de chaque panel (la même que pour redémarrer).
- Il faut pouvoir garder une sauvegarde de plus au départ et deux à l'arrivée. Pterodactyl en accepte souvent deux par serveur toutes les dix minutes.
- Cairn doit joindre les nodes eux-mêmes, pas seulement le panel : les fichiers passent par lui. Il lui faut jusqu'à 512 Mo libres dans son dossier temporaire.
- Pour une copie exacte, arrête aussi le serveur de départ. **Il y a donc une coupure** : Cairn ne déplace pas un serveur allumé.

## Ce que Cairn fait

1. Il vérifie l'état des deux serveurs, la place et les sauvegardes possibles.
2. Il fait sauvegarder les deux serveurs par leur panel. Le fichier `.pteroignore` n'est pas appliqué : tout est copié.
3. Il envoie les fichiers absents ou différents, par morceaux que le node accepte. À l'arrivée, un fichier de même nom est remplacé, les autres restent.
4. Il relit l'arrivée et compare l'empreinte de chaque fichier. Ce qui diffère est renvoyé une fois.
5. Tu essaies le serveur, puis tu décides : **garder**, ou **revenir en arrière**, ce qui remet la destination comme avant.

Une copie coupée se reprend depuis la page **Opérations** : les sauvegardes déjà faites servent encore.
Les sauvegardes de travail sont supprimées à la fin. Celle de la destination d'avant la copie reste sur le panel.

## Ce que Cairn ne fait pas

- Copier les bases de données, les réglages de démarrage, les ports ou les tâches planifiées du panel.
- Relier le service du client au nouveau serveur, changer un nom de domaine, supprimer l'ancien serveur : c'est à toi.
- Envoyer un fichier qui, compressé, dépasse la limite d'envoi du node (« Upload Size ») : augmente-la.
- Avancer deux transferts à la fois : ils attendent leur tour, avec les autres opérations longues.

## Essayé

Avec Pterodactyl 1.15.3 et Wings 1.13.6, deux nodes, 409 fichiers et 189 Mo : copie, retour en arrière, Cairn tué en pleine copie puis reprise,
deuxième copie qui n'envoie que ce qui a changé. Pas encore essayé : Pelican, des sauvegardes gardées sur S3, un serveur de plusieurs dizaines de Go.

## Ajouter un autre système

Un adaptateur qui remplit `core.Mover` et `core.Place` (`internal/core/place.go`) sait donner et recevoir un serveur : une sauvegarde lue en `tar.gz`,
un `tar.gz` à dépaqueter. Le reste (`internal/transfer`, pages, reprise) ne change pas. Pour essayer sur un panel jetable, voir `internal/transfer/live_test.go`.
