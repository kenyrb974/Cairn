# Installing Cairn on a server

*[Version française](INSTALL.md)*

Three ways to run Cairn, from the simplest to the most integrated:

| Method | For | Files |
|---|---|---|
| **Docker Compose** | a server with Docker, MongoDB included | `Dockerfile`, `deploy/compose.yaml` |
| **Linux binary + systemd** | a server without Docker, MongoDB already installed | `deploy/systemd/cairn.service` |
| **Windows** (`start.bat`) | trying it out, or use on your own computer | see the [README](../README.en.md#web-console) |

In every case the console only listens on the machine itself: a reverse proxy
(Caddy, nginx, Traefik) adds TLS in front of it. Read the [security section](#security) before opening the console to the network.

## With Docker Compose

Requirements: Docker 24 or newer with the Compose plugin.

```sh
git clone https://github.com/kenyrb974/Cairn.git cairn && cd cairn
cp deploy/env.example deploy/.env                # MongoDB passwords
cp deploy/cairn.env.example deploy/cairn.env     # API tokens of the sources
cp cairn.example.json deploy/cairn.json          # keep only your sources
chmod 600 deploy/.env deploy/cairn.env
```

1. In `deploy/.env`, set two long, different passwords, for example drawn with `openssl rand -base64 32 | tr -d '/+='`.
   `MONGO_ROOT_PASSWORD` is only for administering MongoDB; Cairn uses `CAIRN_MONGO_PASSWORD`, limited to the `cairn` database.
2. In `deploy/cairn.json`, keep your sources and your alert channels (or remove the `alerts` section) and leave the `store` section as it is: Compose provides `CAIRN_MONGO_URI`.
   Every file named in `cairn.json` or `cairn.env` (finance.json, Proxmox certificate, Google Drive key, backup folder) must be mounted
   into the container: uncomment the matching lines in `deploy/compose.yaml`, with paths as the container sees them (`/etc/cairn/...`).
3. In `deploy/cairn.env`, set the tokens of the declared sources (minimum rights: see the [README](../README.en.md#getting-started)).
   To connect systems or link Cloudflare accounts from the console, add `CAIRN_SECRET_KEY` (from `openssl rand -base64 32`): the container is read-only and cannot create its key.
4. Create the administrator account, then start:

```sh
docker compose -f deploy/compose.yaml run --rm cairn user add -name admin -roles admin -actor "$USER"
docker compose -f deploy/compose.yaml up -d
docker compose -f deploy/compose.yaml logs -f cairn
```

The initial password is shown only once; change it in the console, My account.
The console answers on `http://127.0.0.1:8080` of the server: now add the [reverse proxy](#reverse-proxy-and-tls).

The published image is `ghcr.io/kenyrb974/cairn` (tags `latest` and per version, `linux/amd64` and `linux/arm64`).
Without a registry, `docker compose -f deploy/compose.yaml build` builds it from source.
The image holds only the static binary, on a distroless base, and runs as non-root, read-only, with no Linux capability.

Upgrade: `docker compose -f deploy/compose.yaml pull && docker compose -f deploy/compose.yaml up -d`, after a backup. To pin a version and go back, set `CAIRN_TAG` in `deploy/.env`.
Back up: the database lives in the `cairn_mongo-data` volume; for example
`docker compose -f deploy/compose.yaml exec mongo mongodump --archive -u root -p "$MONGO_ROOT_PASSWORD" --authenticationDatabase admin --db cairn > cairn-$(date +%F).archive`.

Other commands go through the same container, for example
`docker compose -f deploy/compose.yaml run --rm cairn drift` or `... run --rm cairn token create -name grafana -scopes billing,infra -days 365`.

## With the Linux binary and systemd

Requirements: Linux amd64 or arm64 with systemd, and MongoDB 6 or newer (tried with 6, 7 and 8) with a dedicated user:

```js
// in mongosh, connected as an administrator
use cairn
db.createUser({ user: "cairn", pwd: passwordPrompt(), roles: [{ role: "readWrite", db: "cairn" }] })
```

Download the archive of the latest version from the [releases page](https://github.com/kenyrb974/Cairn/releases) and check it:

```sh
VERSION=v0.1.0   # the version you want
curl -LO https://github.com/kenyrb974/Cairn/releases/download/$VERSION/cairn_${VERSION}_linux_amd64.tar.gz
curl -LO https://github.com/kenyrb974/Cairn/releases/download/$VERSION/SHA256SUMS
sha256sum --check --ignore-missing SHA256SUMS
tar xzf cairn_${VERSION}_linux_amd64.tar.gz && cd cairn_${VERSION}_linux_amd64
```

The checksum says the file is complete. To also check that this repository built it, with [GitHub CLI](https://cli.github.com) 2.49 or later
and a GitHub account:

```sh
gh attestation verify cairn_${VERSION}_linux_amd64.tar.gz --repo kenyrb974/Cairn
gh attestation verify oci://ghcr.io/kenyrb974/cairn:${VERSION#v} --repo kenyrb974/Cairn   # the Docker image
```

The list of components of each binary (SBOM, CycloneDX format) is the `.cdx.json` file of the same name.

After v0.2.0-beta.2, you can also build these files yourself: the same code gives the same ones, byte for byte. It takes Linux, Git, Go 1.21 or later
(it downloads the exact version), `jq` and `zip`. Neither the Docker image nor earlier versions compare this way.

```sh
git clone --depth 1 --branch $VERSION https://github.com/kenyrb974/Cairn cairn-$VERSION
cairn-$VERSION/.github/build-release.sh $VERSION
diff SHA256SUMS cairn-$VERSION/dist/SHA256SUMS && echo identical
```

Install the binary, a system user and the configuration:

```sh
sudo install -m 0755 cairn /usr/local/bin/cairn
sudo useradd --system --home-dir /var/lib/cairn --shell /usr/sbin/nologin cairn
sudo install -d -m 0750 -o root -g cairn /etc/cairn
sudo install -m 0640 -o root -g cairn cairn.example.json /etc/cairn/cairn.json
sudo install -m 0640 -o root -g cairn deploy/systemd/cairn.env.example /etc/cairn/cairn.env
sudoedit /etc/cairn/cairn.json /etc/cairn/cairn.env   # your sources, your tokens, CAIRN_MONGO_URI
```

`/etc/cairn/cairn.env` belongs to root and is readable only by the `cairn` group: the service user reads its tokens but cannot change them.
For financial tracking, add `/etc/cairn/finance.json` with the same rights.
To link Cloudflare accounts from the console, set `CAIRN_SECRET_KEY` in `cairn.env` (from `openssl rand -base64 32`): the service cannot write to `/etc/cairn`.

Create the administrator account with the identity and environment of the service, then enable it:

```sh
sudo systemd-run --uid=cairn --gid=cairn -p EnvironmentFile=/etc/cairn/cairn.env -p WorkingDirectory=/etc/cairn \
  --pty --wait --collect /usr/local/bin/cairn user add -name admin -roles admin -actor "$USER"
sudo install -m 0644 deploy/systemd/cairn.service /etc/systemd/system/cairn.service
sudo systemctl daemon-reload
sudo systemctl enable --now cairn
journalctl -u cairn -f
```

The unit limits the service to what it needs: read-only file system, no access to `/home`,
no capability, restricted system calls, IP networking only. `systemd-analyze security cairn` shows the details.

Upgrade: `sudo cairn update apply` backs up, replaces the program, checks it, and puts the old one back if it fails; `sudo cairn update rollback` goes back. See [MISE-A-JOUR.md](MISE-A-JOUR.md) (in French).
By hand: replace `/usr/local/bin/cairn` with the new binary, then `sudo systemctl restart cairn`.
Back up the database first (`mongodump`): it is upgraded at startup, and future versions of Cairn will refuse a database newer than themselves.
Going back: restore the old binary **and** the backup. A version from before the first database upgrade opens it without a warning,
but cannot read a large compressed inventory (over 8 MB) and does not know actions with an “unknown result”.

Monitoring: `/healthz` answers while Cairn runs, `/readyz` only if MongoDB answers too (503 otherwise).
For the rest (readings, tasks, alerts, backup, disk): the page **Settings › State and backup › State of Cairn**, or `GET /api/v1/health?fail=bad` with an API token, which answers 503 when a part is failing.

## Reverse proxy and TLS

Cairn listens on `127.0.0.1:8080`; the reverse proxy receives HTTPS and forwards the requests.
The `-tls-proxy` option (set in the Docker image and in the systemd unit) tells Cairn that TLS is handled in front of it:
session cookies are then marked `Secure`.

With **Caddy**, which gets and renews the certificate by itself:

```
cairn.example.com {
	reverse_proxy 127.0.0.1:8080
}
```

With **nginx** (certificate obtained with certbot, for example):

```nginx
server {
    listen 443 ssl;
    http2 on;
    server_name cairn.example.com;
    ssl_certificate     /etc/letsencrypt/live/cairn.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/cairn.example.com/privkey.pem;
    add_header Strict-Transport-Security "max-age=31536000" always;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;          # required: forms check their origin
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;  # visitor's address, for the attempt limit
        proxy_read_timeout 200s;              # an action reads the sources twice
    }
}
```

The proxy must forward the original `Host` header: Cairn refuses a form whose origin does not match.
For a console reserved to your team, add an IP allow list or a VPN (WireGuard, Tailscale) in front of the proxy.

Without a reverse proxy, Cairn can serve TLS itself: `cairn web -listen 0.0.0.0:8443 -tls-cert cert.pem -tls-key key.pem`.

## Scheduled tasks and alerts

The simplest way: set the tasks in the console, Settings › Configuration. Nothing to mount or restart.

Otherwise, tasks (`tasks.json`, see the [README](../README.en.md#scheduled-tasks-and-overdue-suspension)) run next to the console with `-tasks`.
They write their reports in `reports_dir`, which must be writable while everything else is not:

- **Compose**: `cp tasks.example.json deploy/tasks.json`, set `"reports_dir": "/reports"`, then
  `mkdir deploy/reports && sudo chown 65532:65532 deploy/reports` (the container's user), and uncomment the two volumes and the `command` line of `deploy/compose.yaml`.
- **systemd**: copy `tasks.example.json` to `/etc/cairn/tasks.json` (same permissions as `cairn.json`), set `"reports_dir": "/var/lib/cairn/reports"`,
  and add `-tasks /etc/cairn/tasks.json` to `ExecStart` with `sudo systemctl edit --full cairn`.

`-refresh` and the `inventory` task do the same thing: keep one of them. Overdue suspension stays a simulation until `mode` is `apply`.
The secrets of the [alerts](../README.en.md#alerts) go in the same file as the sources' tokens; check the channels with `cairn alert test`.

## Extensions

[Extensions](EXTENSIONS.md) (in French) need a folder that Cairn can write to, and that nobody else changes. Add to `cairn.json`:

```json
"extensions": { "dir": "/var/lib/cairn/extensions" }
```

- **Compose**: the `cairn-state` volume of `deploy/compose.yaml` is mounted there.
- **systemd**: the provided unit creates `/var/lib/cairn`. An extension written for Node.js needs `MemoryDenyWriteExecute=yes` removed; others do not.
- Secret settings of extensions are sealed with `CAIRN_SECRET_KEY`: set it in both cases.
- Run `cairn extensions` commands with the account and environment of the service (`systemd-run` as above, or `docker compose ... run --rm cairn extensions list`).

**Installed before extensions existed**: replacing the binary is not enough, otherwise installing an extension fails with "read-only file system" or isolation is refused. Also do this:

- **systemd**: add the `"extensions"` line above to `/etc/cairn/cairn.json`, then install `deploy/systemd/cairn.service` again (`sudo install -m 0644 ...` as above). If you changed your unit, keep it and copy at least these two lines from the provided one: `StateDirectory=cairn` and `SystemCallFilter=...`, which allows Landlock and seccomp. Then: `sudo systemctl daemon-reload && sudo systemctl restart cairn`.
- **Compose**: add the `"extensions"` line to `deploy/cairn.json` and copy the `cairn-state` volume from `deploy/compose.yaml`, in both places, then run `up -d` again.

Linux 5.13 or newer with Landlock enabled (`cat /sys/kernel/security/lsm`) is required, and Cairn must not run as root: otherwise it refuses to start an extension.

## Your name, logo and extensions

The `CAIRN_DISTRIBUTION` variable gives the folder of a [custom distribution](DISTRIBUTION.md) (in French). Set it in the
environment of the customer portal too. For the name, logo and colour alone, the Appearance page of the console is enough.

## Language

The console is in French by default. `cairn web -lang en` makes English the default; everyone can switch
language with the link at the bottom of the menu (the choice is kept in a browser cookie).

## Security

What Cairn does by itself:

- **No accidental exposure**: `cairn web` refuses to listen on a network address without TLS (or `-tls-proxy`) and at least one account.
  Until an account exists, the console is read-only and limited to the local machine.
- **Accounts and roles**: each account opens only what its role allows (`ceo`, `accountant`, `staff`, `tech`, `admin`, or `billing`, `infra`, `network`). Passwords of at least 12 characters,
  hashed (PBKDF2-SHA256); two-factor login per account, mandatory for all with `-require-2fa`; 5 sign-in attempts, then one every 12 s; sessions closed after 2 h of inactivity, on password change and on disabling.
- **Forms**: CSRF token, origin check, `HttpOnly` and `SameSite=Strict` cookies.
- **Browser**: a single script, served by Cairn, on the pages of logged-in accounts; none on the login or status page; strict CSP, no framing.
- **API**: one token per tool, limited to its scopes, with an expiry date; only the SHA-256 fingerprint is stored; 10 requests per second.
- **Actions**: plan shown, ID to retype, audit entry before and after each write; nothing is done if MongoDB cannot be reached.

What is left to you:

1. **Secrets**: tokens only go in `deploy/cairn.env` or `/etc/cairn/cairn.env` (mode `0600`, or `0640` root:cairn), never in `cairn.json` or git.
   Give each source the minimum rights from the README table; a read-only key is enough as long as you do not use actions.
2. **TLS everywhere**: console behind HTTPS, and `ca_file` for a self-signed Proxmox. Cairn never disables certificate checks.
3. **MongoDB**: a dedicated user limited to `readWrite` on `cairn`, port not published (Compose does not expose it; natively, `bindIp: 127.0.0.1`), authentication on.
   [MONGODB.md](MONGODB.md) (in French) goes further: encryption, and an audit log that Cairn itself cannot rewrite.
4. **Access**: one account per person, with the narrowest role; disable the accounts of people who leave (they stay in the audit log).
   Revoke an API token as soon as a tool no longer uses it; prefer a short validity.
5. **Network**: keep the console for your team (VPN or IP list on the proxy); the Cairn server needs to reach the sources' APIs, nothing more.
6. **Backups**: back up the `cairn` database (audit log, receipts ledger, accounts, tokens) and test a restore now and then.
   Also keep `CAIRN_SECRET_KEY` (or `cairn.key`), apart from the database: without it, the Cloudflare accounts linked in the console have to be linked again.
   `cairn finance verify` checks that the ledger was neither edited nor truncated.
7. **Updates**: follow the [releases](https://github.com/kenyrb974/Cairn/releases) and check `SHA256SUMS` before installing.

With `-tls-proxy`, the visitor's address (sign-in attempt limit, audit log) is the **last** one of `X-Forwarded-For`, the one your
proxy adds itself. Caddy and Traefik send it by default; nginx needs the `proxy_set_header X-Forwarded-For` line above.
Without this header, all visitors share the same limit. Behind two proxies in a row, the address of the first proxy is used.
Until an account exists, the console can only be read from Cairn's own machine, never through a proxy.

**Stopping**: `systemctl stop` and `docker compose stop` let the action under way finish (60 s at most) and write its result to the audit log.

Found a vulnerability? Contact the maintainer privately (the repository's GitHub security advisories) rather than in a public issue.
