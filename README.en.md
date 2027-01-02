# Cairn

*[Version française](README.md)*

An open source control panel for hosting providers: billing, game panels, network (quick setup of Cloudflare tunnels), monitoring, error handling, announcements and status pages in a single view.

## Goal

Cairn does not replace existing tools. It connects them:

- **Billing**: ClientXCMS, WHMCS, FOSSBilling (services, statuses, due dates, financial tracking), Paymenter (without the financial tracking).
- **Game panels**: Pterodactyl, Pelican (servers, nodes, allocations).
- **Virtualisation**: Proxmox (nodes, VMs and containers).
- **Network**: Cloudflare (DNS, quick setup of Cloudflare tunnels), node firewalls, IPAM.
- **Monitoring and error handling**: detection of issues and drift between systems, health of the sources, alerts and error logging.
- **Communication and status**: announcements, scheduled maintenance and public or private status pages.

## Features

1. **Unified inventory**: one view of customers, services, servers, nodes, VMs and allocations, with a single search (name, email, domain, `IP:port`) that says who holds an address.
2. **Monitoring and error handling**: issue detection, drift report between billing, panels and network, and health of the sources.
3. **Status pages**: real-time availability of nodes, panels and services, incident history and uptime.
4. **Announcements and maintenance**: announcements, scheduled maintenance windows, incident updates and information banners.
5. **Network and Cloudflare tunnels**: quick setup of Cloudflare tunnels, DNS tracking and detection of orphan IPs.
6. **Synchronised and safe actions**: suspend / unsuspend with confirmation, role-based access (CEO, accountant, staff, technician, administrator) and a complete audit log.
7. **Alerts and integrations**: Discord, Telegram, ntfy, email and webhook alerts (serious issue, failed action, unreachable source, then back to normal), JSON REST API (`/api/v1`) with scoped tokens and OpenAPI documentation.
8. **Financial tracking and profitability**: receipts ledger, purchase register, costs per node, contributions and break-even point.
9. **Node outage**: customers and servers hit when a node or a Proxmox host stops, with the emails to notify (to copy, or as CSV; Cairn sends nothing).

## Principles

- **Steer, don't replace**: each system stays the owner of its data.
- **Isolated adapters**: one module per system, with contract tests per version.
- **Secrets outside the repository**: no production key or URL in the code.
- **Audit**: every action is logged.

## Recommended monitoring architecture

To complement Cairn for metrics, logs, alerts and hardware health:

| Software | Use |
|---|---|
| **Prometheus** | Metrics collection |
| **Grafana** | Dashboards |
| **Uptime Kuma** | Service monitoring |
| **Blackbox Exporter** | External probes |
| **Loki** | Log aggregation |
| **Alertmanager** | Alert management |
| **Node Exporter** | Linux system metrics |
| **SMART monitoring** | Disk health |

## Installing on a server

Docker image, Docker Compose stack with MongoDB, Linux binaries (amd64, arm64) and a hardened systemd unit:
step by step, with the reverse proxy and the security checklist, in [docs/INSTALL.en.md](docs/INSTALL.en.md).

```sh
docker compose -f deploy/compose.yaml run --rm cairn user add -name admin -roles admin -actor "$USER"
docker compose -f deploy/compose.yaml up -d      # console on 127.0.0.1:8080, behind your TLS reverse proxy
```

## Configure from the console

Cairn only needs the address of its MongoDB database (`CAIRN_MONGO_URI`). Everything else is set in the console, with an
administrator account, under **Settings › Configuration**.

```sh
export CAIRN_MONGO_URI=mongodb://cairn:...@localhost:27017/cairn
go run ./cmd/cairn user add -name admin -roles admin   # password shown once
go run ./cmd/cairn web                                 # http://127.0.0.1:8080
```

- **Systems**: ClientXCMS, WHMCS, Paymenter, FOSSBilling, Pterodactyl, Pelican, Proxmox, Cloudflare and backups. Each connection is tested before it is saved.
  None is mandatory: with no system connected, accounting, deadlines, status page, notices and team accounts still work.
- **Automatic tasks**: Cairn reads the systems every 15 minutes and makes the reports and reminders you turn on. After a stop, a missed task
  is done once. The suspension of late payers stays a simulation until an administrator confirms otherwise.
- **Alerts** and **Finances**: what the `alerts` section of `cairn.json` and `finance.json` used to hold.
- **Entered by hand**: the "Add" buttons of the Customers, Services and Machines pages save a customer, a service or a VPS (provider, address, cost,
  customer, renewal, where its backups are) with no system connected. These entries are marked as entered by hand and Cairn never suspends them.
  No password or SSH key is asked.

**Console or files?** What is set in the console wins; the files apply to the rest and are never changed. One button copies everything that comes
from the files. Then reduce `cairn.json` to its `store` section, or remove it when `CAIRN_MONGO_URI` is enough: as long as it lists sources, their
environment variables are required at startup. A backup folder (`dir`) can only be picked in
the console among those allowed by `CAIRN_BACKUP_DIRS` (see [docs/BACKUPS.md](docs/BACKUPS.md)).

Secrets are encrypted before being saved and never shown again. Back up the key (`cairn.key` or `CAIRN_SECRET_KEY`).

## Getting started

Requirements: Go 1.26 or newer. The only external dependency is the official MongoDB driver, isolated in `internal/store/mongostore`.

```sh
go test ./...                       # contract tests, without any real server
cp cairn.example.json cairn.json    # cairn.json is ignored by git
export CAIRN_PTERO_EU_TOKEN=ptla_...  # Application key, read-only is enough
go run ./cmd/cairn stats
go run ./cmd/cairn inventory        # add -json for JSON output
go run ./cmd/cairn drift            # drift report; exit code 2 on a serious issue
go run ./cmd/cairn drift -rules     # list of rules

# These commands need MongoDB ("store" section of cairn.json)
export CAIRN_MONGO_URI=mongodb://cairn:...@localhost:27017/cairn
go run ./cmd/cairn inventory -save                          # keeps a history
go run ./cmd/cairn suspend -service clientxcms:main:1234    # asks for confirmation
go run ./cmd/cairn unsuspend -service clientxcms:main:1234
go run ./cmd/cairn audit -since 24h
```

Supported sources: Pterodactyl, Pelican, PufferPanel (read-only, except the restart of a server), ClientXCMS, WHMCS (public HTTP API), Paymenter, FOSSBilling, Cloudflare, OVHcloud and PowerDNS (read-only, except the domains of a server that moved) and Proxmox VE (read-only, except the restart of a customer's VPS).
Minimum key rights:

| System | Read (inventory, stats, drift) | Also for suspend / unsuspend |
|---|---|---|
| ClientXCMS | `customers:index`, `services:index`; `tickets:index`, `tickets:show` for tickets | `services:suspend`, `services:unsuspend` |
| Pterodactyl / Pelican | Application key with read on servers, nodes, allocations, users | write on servers |
| PufferPanel | OAuth2 client created in an administrator's account (ID in `identifier_env`, secret in `token_env`). It has every right of that account | No suspension; the same client restarts a server |
| WHMCS | API role limited to `GetClients`, `GetClientsProducts`, restricted by IP | `ModuleSuspend`, `ModuleUnsuspend` |
| Paymenter | Admin API key with `View Users`, `View Services`, `View Products`; `View Tickets`, `View Ticket Messages` for tickets | `Update Services`, and write on servers for the panel key |
| FOSSBilling | API key of a separate staff account whose group has `client.view`, `order.view`; `invoice.view` and `invoice.manage_transactions` for the accounting; `support.view` for tickets. `manage_transactions` also allows writing: FOSSBilling has no right to only read transactions | `order.manage`, and write on servers for the panel key |
| Cloudflare | `Zone Read`, `DNS Read` and `Cloudflare Tunnel Read`; `account` is optional, the account is found from the zones | `DNS Edit`, optional, to change the domains of a server that moved |
| OVHcloud (domains) | three keys with `GET` on `/domain/zone` and `/domain/zone/*`; type `ovh`, application key in `identifier_env`, secret in `token_env`, consumer key in `client_token_env` | `PUT` on `/domain/zone/*/record/*` and `POST` on `/domain/zone/*/refresh`, optional, to change the domains of a server that moved |
| PowerDNS | the API key (type `powerdns`); it can do everything, keep it on a private network or behind an https proxy | the same key, for the domains of a server that moved |
| Loki | None when it runs on the same machine; otherwise the password of the reverse proxy, read access. See [docs/LOGS.md](docs/LOGS.md) (in French) | — (read-only) |
| Prometheus | None when it runs on the same machine; otherwise the password of the reverse proxy, read access. See [docs/PERFORMANCES.md](docs/PERFORMANCES.md) (in French) | — (read-only) |
| Proxmox VE | API token with privilege separation, `PVEAuditor` role on `/`; variable in the form `user@realm!tokenid=secret` | `VM.PowerMgmt` on the VPS to restart |
| MongoDB | — | dedicated user, `readWrite` role on the `cairn` database only; narrower with [docs/MONGODB.md](docs/MONGODB.md) |

Proxmox often uses a self-signed certificate: copy `/etc/pve/pve-root-ca.pem` from the server and set it in `ca_file`. TLS verification is never disabled.

An action always follows the same path: plan shown, service ID to retype, action in billing, check by reading billing and then the panel again, and a direct action on the panel only after a second confirmation. An audit entry is written before and after each write; if MongoDB cannot be reached, nothing is done.
The full design is in [docs/DESIGN.md](docs/DESIGN.md) (in French).

## Financial tracking

Cairn keeps your **receipts ledger** and your **purchase register** from the paid invoices
of ClientXCMS and WHMCS, without replacing them, and computes month by month URSSAF contributions, CFE,
costs (nodes, Plesk / cPanel licences, recurring costs), profit and break-even point (French micro-enterprise rules).
Details and rate sources: [docs/FINANCE.md](docs/FINANCE.md) (in French).

```sh
cp finance.example.json finance.json          # ignored by git: your figures stay with you
go run ./cmd/cairn finance sync               # imports paid invoices (no duplicates)
go run ./cmd/cairn finance ledger             # receipts ledger; -kind purchase for purchases; -csv
go run ./cmd/cairn finance report -year 2026  # filters: -node, -offer, -source, -category; -csv, -json
go run ./cmd/cairn finance dues               # what to pay (URSSAF, CFE, suppliers) and late customers
go run ./cmd/cairn finance add-purchase -date 2026-02-15 -amount 49,90 -supplier OVH -method card -ref FR-123 -category hardware
go run ./cmd/cairn finance cancel -seq 12 -reason "duplicate"   # cancelling entry, never an edit
go run ./cmd/cairn finance refund -seq 12 -amount 1,50 -date 2026-02-15 -reason "outage"   # records a refund already made, partial or full
go run ./cmd/cairn finance verify             # checks that nothing was changed
```

**Offers and prices** works out the cost of each offer from its size, then its price from your margin, fees and contributions (or keeps the price
you force). **Contributions** lists the revenue to declare to URSSAF for each period, with the estimate and the deadline.

In the console, **Cash flow** estimates the balance of your accounts over the next 3, 6 or 12 months, and **Checks** lists what does not add up
between services, invoices and payments. **Cancellations** shows which services stop, when and in which offers, and **Simulation** tries a new price or a
promotion without changing anything. **By machine** compares what each machine brings in and costs, and **Coming needs** says when room will run out and how many
machines to order. Four other pages follow who pays, when and with what: **To pay** (URSSAF and CFE deadlines computed from the `dues`
section of `finance.json`, supplier bills, one-off or repeating), **Unpaid by customers** (pending invoices of ClientXCMS and WHMCS, and
expected payments entered by hand), **Payments made and received** (by method and by card or account) and **Bank** (Shine OFX and Vivid Business CAMT.053 statements,
compared with the ledger).
Cairn **records** payments and never sends money. URSSAF and CFE amounts are estimates.

Additional permissions: `invoices:index` for ClientXCMS, `GetInvoices` and `GetInvoice` for WHMCS.

## Customer portal

`cairn portal` serves a separate site for your customers: their services, backups, protections, statistics, notifications and
collaborators, plus an API. If you allow it, they also restart their servers, and make, download or restore their backups. Each customer only sees what is theirs, and the console never needs to be public.
Sign-in by password, with an OpenID Connect provider or from your own site. Setup: [docs/PORTAL.md](docs/PORTAL.md) (in French).

## Your own version

Set your name, logo and colour in the console (Settings, Configuration, Appearance). To repeat the same setup elsewhere, with your
extensions and default settings, keep it all in a folder: a distribution. The code of Cairn does not change, so updates keep coming.
Guide: [docs/DISTRIBUTION.md](docs/DISTRIBUTION.md) (in French).

## Extensions

An extension adds a page, a dashboard block, an API route or a reaction to events. It is a separate, isolated program
that only reads what you approve and cannot change your systems through Cairn. At most it suggests an action, which you approve or refuse.
It can also connect a system Cairn does not know: its servers are then measured, restarted and backed up like the others, when Cairn asks for it.
Install one from the console (Settings, Extensions) or with `cairn extensions`.

Using them: [docs/EXTENSIONS.md](docs/EXTENSIONS.md). Writing one: [docs/EXTENSION-SDK.md](docs/EXTENSION-SDK.md) (both in French).

## Backing up Cairn itself

Settings › Cairn backup: an encrypted copy of the database, keys, files and extensions, every night and on demand. Each copy is read back before it is kept.
A restore checks the file, shows what changes and keeps a copy of the current state. Details (in French): [docs/RESTORE.md](docs/RESTORE.md).
When something does not work: [docs/DEPANNAGE.md](docs/DEPANNAGE.md) (in French), sorted by error message. What changes between versions: [CHANGELOG.md](CHANGELOG.md) (in French).

```sh
go run ./cmd/cairn selfbackup create             # back up now
go run ./cmd/cairn selfbackup verify  <file>     # reads everything, changes nothing
go run ./cmd/cairn selfbackup restore <file>     # Cairn stopped; shows the plan, then asks
sudo cairn update apply                            # updates a systemd installation, see docs/MISE-A-JOUR.md
sudo cairn update rollback                         # back to the previous version
```

## Explain an outage

An AI model of your choice, local or online, suggests possible causes from a log or an issue. It is off by default, you read the
masked text before anything is sent, and it can take no action. Details: [docs/ASSISTANT.md](docs/ASSISTANT.md) (in French).

## Scheduled tasks and overdue suspension

Cairn can run the inventory, the payment import, a daily drift report, a weekly report and the
suspension of overdue services by itself. Everything is set in the console (Settings › Configuration), or in `tasks.json` (ignored by git):

```sh
cp tasks.example.json tasks.json
go run ./cmd/cairn tasks list                                 # enabled tasks and their next run
go run ./cmd/cairn tasks run -name overdue -simulate          # who would be suspended, touching nothing
go run ./cmd/cairn web -tasks tasks.json                      # next to the console, or: cairn tasks serve
```

Schedules: `every 15m`, `daily 06:00`, `weekly mon 07:00`, in `time_zone`. Reports go to `reports/` and each run to the audit log.

Overdue suspension is **a simulation by default**: only `"mode": "apply"` acts. Even then it suspends at most
`max_per_run` services per run (5), does nothing above `abort_above` candidates (20), respects the exclusions,
and follows the same path as `cairn suspend`. The direct action on the panel needs `panel_fallback`.

## Web console

On Windows, double-click `start.bat`: it builds Cairn, loads your tokens from `cairn.env.bat`
(template: `cairn.env.example.bat`, ignored by git), starts the console and opens the browser.
On first run it creates `cairn.env.bat`: put the MongoDB address in it, the rest is set in the console.
`start.bat compte` creates your administrator account. `start.bat demo` shows the console with fake data
and fake systems (accounts `demo`, `ceo`, `comptable`, `staff` and `technicien`, password `demo-cairn-2026`: one per role): you can try the actions there without risk.

The console is in French by default; `cairn web -lang en` makes English the default, and everyone can
switch with the link at the bottom of the menu.

Each account has a role, and its menu only shows what concerns it. The server checks the same rights on every page and every action:

| Part of the console | CEO (`ceo`) | Accountant (`accountant`) | Staff (`staff`) | Technician (`tech`) |
|---|---|---|---|---|
| Issues | see | | see | see |
| Customers and services | see, suspend, unsuspend | see | see, suspend, unsuspend | |
| Accounting and figures | see, entries, import | see, entries, import | | |
| Servers, machines, backups | see | | see | see, refresh, act on the panel |
| Domains and network | see | | see | see and act |
| Status page and notices | see, publish | | see, publish | see, publish |
| Action history | see | | | |
| Connected systems | see | | | see |
| Team and roles | see | | | |
| AI explanations | ask | | ask | ask |
| API tokens | | | | |

Search and the Changes page are open to every account, but only show what the role may see.
Deadlines, unpaid invoices, payments and the bank follow accounting; room left and the customers hit
by an outage follow the servers; Cloudflare accounts follow the network.

`admin` does everything, including creating accounts, changing roles and managing API tokens. Amounts (payments, machine costs)
only show to roles that have accounting. An account can hold several roles: the rights add up.
The former roles still work: `billing` (customers, services and accounting), `infra` (servers, status page) and
`network` (network), each with the issues.

Each action reads the sources again, shows the plan, asks you to retype
the ID involved, then goes to the audit log (intent before, result after, under the account's name).
Forms are protected (CSRF token, same origin), sessions expire after 2 h of inactivity
and close when the password changes or the account is disabled.
Server-side rendering, a single stylesheet (light and dark theme), and one small dependency-free script for the search suggestions (the console works without it).

**Search.** From two characters on, the field at the top of each page suggests the matching customers, services, servers, machines (physical and virtual) and
domains, by IP address too. Arrows to choose, Enter to open, Escape to close. Everyone only sees what their role may open.

**Restart a server.** The "Restart…" button on a Pterodactyl or Pelican server's page (Technician or Administrator role) shows the
current state, asks you to type the identifier again, sends the order once, then checks on the panel that the server is back.
These panels only allow it with a **client** key (`ptlc_…` or `pacc_…`) of an administrator account: add it in
Settings › Configuration › Systems, or in an environment variable named by `client_token_env` in the source of `cairn.json`. Without it, Cairn restarts nothing.

**Keep the customers of a node apart.** `cairn netguard`, optional, is installed on a node and stops containers from reaching each other, except the links you choose
in the console or in a file, for example a proxy and its servers. It first observes, without blocking anything. See [docs/NETGUARD.md](docs/NETGUARD.md) (in French).

**Transfer a server.** "Copy to another server…" sends the files of a Pterodactyl or Pelican server to another one, across nodes or panels,
compares every file, then lets you keep the copy or go back. It can carry over the startup variables and the schedules, then link the service to the new server. The source server is never changed. A server of another provider is imported from its panel or from an archive. See [docs/TRANSFERTS.md](docs/TRANSFERTS.md) (in French).

**Runbooks.** Write once what to do when a problem comes up. Cairn offers the runbook on the matching anomaly and keeps who did what. See [docs/PROCEDURES.md](docs/PROCEDURES.md) (in French).

**Room left.** My machines › Room left adds up the memory and disk sold on each Pterodactyl or Pelican node, says how many
servers of a given size still fit, and recommends the node for the next one.

**Growth.** Customers › Growth shows, month by month, the customers and services that came and left, the share of customers kept, how
long they have been here and the latest departures. Cairn keeps one count per month and billing system, even when `inventory_ttl` deletes the
inventories: nothing is shown before the first count. Amounts (renewals, first payments), taken from the receipts book, need access to
accounting.

**Two-factor login.** Each account can turn it on in My account: scan the QR code with an authenticator app, then
sign-in asks for a 6-digit code after the password. Ten single-use recovery codes are shown once. Lost phone: another
administrator removes it in Settings › Team and roles, or `cairn user 2fa-off -name NAME` on the server.
`cairn web -require-2fa` makes it mandatory for every account.

```sh
go run ./cmd/cairn user add -name admin -roles admin        # initial password drawn at random, shown once
go run ./cmd/cairn user add -name accounting -roles accountant
go run ./cmd/cairn user list
go run ./cmd/cairn user roles -name accounting -roles staff      # changes the role, effective at once
go run ./cmd/cairn user passwd -name accounting             # new password, shown once
go run ./cmd/cairn user disable -name accounting            # disabled, never deleted (the audit log keeps who did what)
go run ./cmd/cairn web -refresh 15m -finance finance.json   # http://127.0.0.1:8080
```

As long as no account exists, the console is read-only and only listens on this machine.
To open it to the network, it needs TLS and at least one account, otherwise `cairn web` refuses to start:

```sh
go run ./cmd/cairn web -listen 0.0.0.0:8443 -tls-cert cert.pem -tls-key key.pem
```

Behind a reverse proxy that adds TLS, keep `-listen 127.0.0.1:8080` and add `-tls-proxy`.
Old addresses (`/clients`, `/finance`…) redirect to the new ones.
Demo console without `start.bat`: `CAIRN_WEB_DEMO=127.0.0.1:8099 go test ./internal/web -run TestDemoServe -timeout 0`.

### Subdomains, tunnels and Cloudflare accounts

The Network page shows, for each subdomain: the customer and service behind it, the path (Cloudflare tunnel, proxy,
exposed IP), the tunnel it goes through and its state, the final target, and what is wrong (tunnel deleted or down,
missing route, missing DNS, stopped service). Customer, service and server pages list their subdomains.

Cairn links a subdomain to a service by the server's address and port, the service's domain name or the server's name.
An uncertain link is marked "to confirm"; a link made by hand always wins.

To link an account: Network › Domains, "Cloudflare accounts" tab, open the token creation link, check the three read rights
(`Zone`, `DNS`, `Cloudflare Tunnel`), then paste the token. It is checked, encrypted (AES-256-GCM) and never shown
again. The key is in `cairn.key`, created next to `cairn.json`, or in `CAIRN_SECRET_KEY`: without it, the accounts
have to be linked again. Keep it safe, apart from the database.

Limits: in a DNS (Cloudflare, OVHcloud, PowerDNS), Cairn only changes where a record leads, after a transfer, when you confirm it. The routes of a tunnel configured on the server (`config.yml`) are not
visible through the API. `cairn stats`, `cairn drift` and `cairn inventory` without `-save` only read `cairn.json`,
not the accounts linked in the console.

## API

The console exposes a JSON API under `/api/v1`: read access to everything the console shows, with the same filters,
and the same actions. Each tool gets its own token, limited to its scopes:
`billing`, `infra`, `network`, `audit` to read, `billing:write` and `infra:write` to act.
Finer ones: `customers` and `finance` (the two halves of `billing`, with `:write` to act), `status` and `issues` to read.
Only a SHA-256 fingerprint of the token is stored; creation and revocation are logged.
Tokens are managed in Settings › API tokens, or on the command line:

```sh
go run ./cmd/cairn token create -name grafana -scopes billing,infra -days 365   # shown only once
go run ./cmd/cairn token list
go run ./cmd/cairn token revoke -id 1a2b3c4d
curl -H "Authorization: Bearer cairn_…" "http://127.0.0.1:8080/api/v1/services?status=active&per_page=50"
```

Actions are `POST` requests with a JSON body, and need the same confirmation as the console:

```sh
curl -X POST -H "Authorization: Bearer cairn_…" -H "Content-Type: application/json" \
  -d '{"confirm":"1234"}' "http://127.0.0.1:8080/api/v1/services/clientxcms:main:1234/suspend"
```

| Route | Scope | Effect |
|---|---|---|
| `POST /api/v1/services/{ref}/suspend`, `/unsuspend` | `billing:write` | `confirm` = service ID; `confirm_server` allows the direct action on the panel if the token also has `infra:write` |
| `POST /api/v1/finance/entries` | `billing:write` | records a receipt or a purchase |
| `POST /api/v1/finance/entries/{seq}/cancel` | `billing:write` | reversing entry, `confirm` = the number |
| `POST /api/v1/finance/entries/{seq}/refund` | `billing:write` | records a partial or full refund; `known` = refunds already recorded (sends no money) |
| `POST /api/v1/finance/dues/{key}/pay` | `billing:write` | records the payment of a deadline (sends no money) |
| `POST /api/v1/finance/sync` | `billing:write` | imports paid invoices and reads the unpaid ones |
| `POST /api/v1/inventory/refresh` | `infra:write` | reads the sources again, saves the inventory |

The full list is in the console (Settings › API documentation) and as OpenAPI 3.1 at `/api/v1/openapi.json`,
generated from the same table as the router. Amounts as decimal strings (`"12.50"`), 10 requests per second.
The audit log names the author `api:<token name>/<id>`. API error messages are in French for now.

## Alerts

Cairn warns you on Discord, Telegram, ntfy, by email or on any webhook when a serious issue appears (`drift`), a source stops
answering (`source`), an action or scheduled task fails (`action`), a bill of yours is due soon or late (`due`), a domain name or certificate is about to expire (`expiry`), a server copy waits for your decision (`transfer`), or moves forward (`progress`, only for a channel that asks for it), a machine is saturated or a disk soon full (`capacity`), a watched site, port or DNS name stops answering (`check`), an incident is declared or an outage has none (`incident`), a server keeps stopping on its own (`stops`), or an extension has something to say (`extension`), and again when issues and sources are back to normal.
Channels are set in the console, or declared in the `alerts` section of `cairn.json` (see `cairn.example.json`); secrets stay in environment variables.
A problem is sent once, then again every `repeat` (6 h by default, `"0"` for never). Messages are in French for now.

```sh
go run ./cmd/cairn alert test                 # sends a test message to every channel
go run ./cmd/cairn web -refresh 15m           # watches continuously
```

## Automations

Your own rules, written in the console (Settings, Automations): "when a backup fails, write to Discord", with a threshold,
a duration, hours, a trial that sends nothing and a history. They can also chain steps, such as restarting a server, once a person agrees or, if an administrator allows it, without waiting.
Details: [docs/AUTOMATIONS.md](docs/AUTOMATIONS.md) (in French).

## License

Apache License 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).

## Attribution

By convention, a Cairn deployment shows "Powered by Cairn" at the bottom of the page with a link to this repository. This is not required by the license; it is asked by the maintainers.

## Contributing

Contributions are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md) (in French), and open an issue first to discuss a significant change.
Console text is written in French in the templates; the English catalog is `internal/web/i18n_en.go`, and `go test ./internal/web` lists any French text left without English.
