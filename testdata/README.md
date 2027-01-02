# Fixtures des tests de contrat

Une arborescence par système et par version d'API : `testdata/<système>/<version>/`.

## Provenance

### Réponses réelles

Capturées le 24 décembre 2026, puis anonymisées : textes, e-mails, adresses, identifiants
et montants remplacés ; dates, ports et tailles d'origine. Elles viennent de serveurs de
test, sans vrais clients.

- `pterodactyl/v1/*.json` et `clientxcms/v1/*.json` : une même capture, dont les
  identifiants se correspondent d'un système à l'autre.
- `pterodactyl/v1/client/*.json` : une autre capture du même panel. Ses identifiants ne
  correspondent pas à ceux de la première.
- `pterodactyl/v1/empty/` : panel sans serveur ni nœud (`servers_page1.json` avec
  `per_page=1`).

Deux cas ont été préparés dans la base de données, et non par un usage normal :

- `clientxcms/v1/invoices_refunded_page1.json` : copie d'une facture payée dont le statut,
  le numéro et l'uuid ont été modifiés. Un vrai remboursement peut avoir une autre forme.
- `pterodactyl/v1/servers_page1.json` : l'`external_id` du serveur a été vidé.

### Vrai logiciel, lignes inventées

- `loki/v3/*.json` : réponses d'un Loki 3.7.11 jetable, capturées le 24 décembre 2026. Les
  lignes de log ont été écrites pour le test ; le mot de passe qu'on y voit est faux.

- `paymenter/v1/*.json` : réponses d'un Paymenter 1.6.3 jetable, capturées le 31 décembre 2026.
- `pufferpanel/v3.0/*.json` : réponses d'un PufferPanel 3.0.9 jetable et de son second node, capturées le 1er janvier 2027 (`backups.json` : le 2) ; les listes de droits (`scopes`) sont raccourcies.
- `fossbilling/v0.8/*.json` : réponses d'un FOSSBilling 0.8.9 jetable, capturées le 31 décembre 2026 ; les champs `hash` sont remplacés.
  Clients, services et tickets ont été écrits dans sa base pour le test.

### Écrits à la main

- Les dossiers `cas-limites/` : cas absents des captures (factures en attente ou refusées,
  client absent, dates SQL, sauvegardes échouées ou en cours...).
- `pterodactyl/v1/client/cas-limites/resources.json`, d'après `StatsTransformer` de Pterodactyl et `StatsData` de Pelican.
- `clientxcms/v1/cas-limites/ticket*.json`, d'après le code source de ClientXCMS, et `discord/`, d'après sa documentation.
- Tous les fichiers des autres systèmes, d'après le code source des panels (`ServerData` de
  Pelican) ou la forme attendue des API. Les mesures de Proxmox (`cluster_usage.json`, `node_rrddata.json`) suivent sa documentation.

Remplace-les par des réponses réelles **anonymisées** dès que possible : emails en
`@example.com`, IP dans `203.0.113.0/24` ou `198.51.100.0/24`, aucun jeton ni nom de
domaine réel.
