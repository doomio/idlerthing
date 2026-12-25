# idlerthing

A lightweight, single-binary, self-hosted inventory for hosting services —
inspired by my-idlers, reimplemented in Go. Track servers, shared hosting,
reseller hosting, seedboxes, domains, and misc services with pricing and
due-date awareness, labels, notes, IPs (with whois), DNS records, and YABS
benchmarks. SQLite storage, no cgo, no external services required.

## Features

- **Inventory** — six service types with dense, htmx-powered list pages
  (search, sort, status tabs), forms, and detail pages.
- **Dashboard** — monthly cost (converted via live exchange rates), due-soon
  list with automatic due-date rollover, recently added, spec summary.
- **Labels, notes, IPs, DNS** — attachable to every service; whois refresh
  via ipwho.is; lazy due-date advancement.
- **Settings** — a pop-up over whatever page you are on: currencies,
  due-soon window, theme (dark/light), accent, password change, API token
  management, and whether servers you are not keeping count towards the
  cost totals.
- **JSON API** — Bearer-token read access to everything, full CRUD for
  servers, paginated.
- **Export/import** — full JSON export plus a CSV zip for spreadsheets. Restore
  with `idlerthing import`, which reads this app's own JSON export, a
  my-idlers JSON dump, or a my-idlers CSV — the format is detected from the
  file, not from its extension.
- **YABS** — signed ingest URLs (or paste) for yabs.sh results, a per-server
  dashboard of its history, and a fleet overview with provider statistics.
- **PulsedMedia provider** — put a read-only customer-API key on a provider
  and its services sync into a fleet view: disk against quota, traffic,
  CPU-hours, torrents, next renewal and monthly cost, per box and in total.
- **Public page** — optional read-only `/public` server list.

## Demo

These screenshots use invented data from the [screenshot harness](scripts/screenshots/README.md); no live account or host is shown.

![PulsedMedia fleet view with synthetic trophy seedbox, storage, traffic, CPU and torrent usage](docs/screenshots/fleet.png)

![Dashboard with synthetic inventory and fleet-cost breakdown](docs/screenshots/dashboard.png)

<details>
<summary>More screenshots</summary>

![Seedbox inventory with sample entries](docs/screenshots/seedboxes.png)

![Provider settings showing a write-only API key field](docs/screenshots/providers.png)

![Servers list with adjustable columns](docs/screenshots/servers.png)

</details>

## Quick start

```sh
make build
./idlerthing
# open http://127.0.0.1:8080 — log in as admin@localhost
```

On first run an admin user is created with a generated password, written to
`<IDLER_DB>.admin-password` at mode 0600; stderr names the file **once** (look
for `First run: the admin password is in ...`). Read it, sign in as
`admin@localhost`, and the file is deleted automatically. The password never
goes to the log stream, because a journal entry is retained, group-readable,
and often forwarded long after you need the credential. To choose the password
instead, set `IDLER_ADMIN_PASSWORD` (8–72 bytes, the same policy as
**Settings → Account**) before the first start.

## systemd

`idlerthing.service` (repo root) runs the app as a hardened dynamic user:

```sh
sudo install -m 0755 idlerthing /usr/local/bin/idlerthing
sudo install -m 0644 idlerthing.service /etc/systemd/system/idlerthing.service
sudo install -d -m 0750 /etc/idlerthing
sudo install -m 0600 /dev/null /etc/idlerthing/idlerthing.env
sudo systemctl daemon-reload
sudo systemctl enable --now idlerthing
```

The env file stays empty unless you want to set variables explicitly. On first
start the generated admin password is written next to the database at 0600 and
the journal names the file, never the secret:

```sh
sudo journalctl -u idlerthing | grep 'admin password'
sudo cat /var/lib/idlerthing/data/idlerthing.db.admin-password
```

The first successful login deletes it, so read it before you sign in. If the
file is already gone, `idlerthing passwd` sets a new one (stop the service
first, and point `IDLER_DB` at the real database — see [CLI](#cli-commands)).

The database lands in `/var/lib/idlerthing/data/` (default `IDLER_DB` is
relative to the unit's `WorkingDirectory`). See the comments in the unit file
for memory limits, hardening notes, and the `CAP_NET_RAW` caveat for the
in-app ping tool.

## Docker

Each release also publishes a multi-arch (`linux/amd64`, `linux/arm64`) image
to `ghcr.io/alteredparadox/idlerthing`, tagged `X.Y.Z`, `X.Y` and `latest`. It
is the same static binary on Alpine. It runs as uid 10001 and keeps the
database and the generated YABS secret in the `/var/lib/idlerthing` volume.

[`deploy/docker/docker-compose.yml`](deploy/docker/docker-compose.yml) runs it
hardened: a read-only root, no capabilities and `no-new-privileges`. The port is
published on `127.0.0.1:8080` only, for a reverse proxy on the host to front:

```sh
cd deploy/docker
docker compose up -d
docker compose logs idlerthing | grep 'admin password'   # first run only
```

The image sets `IDLER_ADDR=0.0.0.0:8080` (inside the container) and
`IDLER_DB=/var/lib/idlerthing/data/idlerthing.db`. Other variables from
[Configuration](#configuration) go in the compose `environment:` block, or in
an optional `deploy/docker/idlerthing.env` (mode 0600) for secrets such as
`IDLER_ADMIN_PASSWORD`. The subcommands work through `exec`:

```sh
docker compose exec idlerthing idlerthing version
docker compose exec idlerthing idlerthing passwd     # generates and prints a new password
docker compose exec -T idlerthing idlerthing passwd < password.txt   # or supply your own
docker compose exec -T idlerthing idlerthing import /dev/stdin < backup.json
```

`import` reads the backup from standard input. `docker compose cp` into the
container fails, because the root filesystem is read-only.

Notes:

- **Behind a proxy is the supported shape.** The compose file sets
  `IDLER_BEHIND_TLS_PROXY=1`. The host proxy's connections to
  `127.0.0.1:8080` arrive from the Docker gateway address, so the proxy's
  `X-Forwarded-For` is the only source of the real client address. In this
  mode idlerthing trusts the header's **last** address for login rate limiting
  and fail2ban. That is safe only while the host proxy is the only thing that
  can reach port 8080. That holds when all three of these are true:
  - **Docker Engine 28.0 or newer.** Older engines let other hosts on the same
    L2 segment reach loopback-published ports
    ([Docker docs](https://docs.docker.com/engine/network/port-publishing/#publishing-ports)).
    Check with `docker version`, or firewall the port yourself.
  - **No untrusted containers on idlerthing's network.** Containers on the same
    network bypass the published port. The compose file's network holds only
    idlerthing; keep it that way.
  - **The proxy appends or replaces the final `X-Forwarded-For` entry** with
    the address it saw. Caddy's `reverse_proxy` does this by default, and so
    does nginx with
    `proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for`.

  To serve plain HTTP on a LAN without a proxy, publish the port on the LAN
  address and **remove** `IDLER_BEHIND_TLS_PROXY`. Otherwise any client could
  forge the header, and session cookies would be `Secure`-only over HTTP.
- **The ping tool works** without `CAP_NET_RAW`. Docker allows unprivileged
  ICMP sockets by default (`net.ipv4.ping_group_range`), unlike the hardened
  systemd unit.
- **fail2ban** stays on the host. The compose file logs to journald with
  `tag: idlerthing`, which the shared filter matches unchanged. Install
  [`deploy/docker/fail2ban-jail.local`](deploy/docker/fail2ban-jail.local) in
  place of the systemd jail (`sudo fail2ban-regex -m CONTAINER_NAME=idlerthing
  systemd-journal /etc/fail2ban/filter.d/idlerthing.conf` checks it). Its
  comments cover the `DOCKER-USER` case for a publicly published port.
  On a host without journald (Docker Desktop, non-systemd distros), delete the
  compose `logging:` block, because the container won't start with it.
- **Backups:** the `idlerthing_data` volume holds the whole state. Use the
  export/import below, or stop the container and copy the volume.
- **Package visibility:** the release workflow checks that each image tag is
  anonymously pullable before it cuts the Release. If GHCR ever creates the
  package as private, the run stops there. Set the package to public once
  (package settings → Change visibility), then re-run the failed jobs. The
  re-push is idempotent.
- **Build locally:** `make docker` builds `idlerthing:local`, stamped with
  `git describe`. Run it with
  `IDLERTHING_IMAGE=idlerthing:local docker compose up -d`.

## Banning brute-force logins (fail2ban)

idlerthing logs authentication events to stderr — the systemd journal — in a
fail2ban-friendly form. The binary calls `log.SetFlags(0)` because journald
already stamps every entry, so the logged message is exactly:

```
WARN login: failed authentication from=203.0.113.7 user=someone@example.com
WARN login: rate-limited from=203.0.113.7
WARN login: failed password-change verification from=203.0.113.7
INFO login: authenticated from=203.0.113.7 user=admin@localhost
```

The attempted username is attacker-controlled, so it is only ever emitted
**after** the address (and slog escapes it) — a crafted value cannot shift the
filter's `<ADDR>` capture. fail2ban's systemd backend presents each entry as
`host idlerthing[pid]: message`; the filter's prefix pattern absorbs that, so
it matches both the journal and a plain log file. Successful logins are
audited in the same stream and excluded by the filter's `ignoreregex`.
Blocked attempts log at most once per minute per source, so a flood of
already-refused requests cannot amplify into unbounded journald writes.

Built-in limits, independent of fail2ban: 10 attempts per minute per source
(shared by the login form and the Settings → Account password change and API
token generation, so a stolen session cannot guess the real password
unthrottled) and 10 per minute per account. The per-account limit spares
addresses that have signed in before, so a stranger hammering the admin
account cannot lock the owner out from a familiar address — it still applies
in full to everyone else. A "source" is an IPv4 address or an IPv6 /64, and
the limiter tracks at most 4096 of them. A flood of more distinct sources
than that is refused without being logged per address (one
`WARN login: limiter saturated` line per minute instead, which the filter
does not match), and addresses that have signed in before keep their own
budget throughout, so the owner can still get in.

A ready-made filter and jail ship in [`deploy/fail2ban/`](deploy/fail2ban):

```sh
sudo install -m 0644 deploy/fail2ban/idlerthing.conf /etc/fail2ban/filter.d/idlerthing.conf
sudo install -m 0644 deploy/fail2ban/jail.local      /etc/fail2ban/jail.d/idlerthing.conf
sudo fail2ban-regex systemd-journal /etc/fail2ban/filter.d/idlerthing.conf  # expect matched > 0 once a failed login is in the journal
sudo systemctl restart fail2ban
sudo fail2ban-client status idlerthing
```

> **The address is only the real client when the deployment says so.** It is
> idlerthing's rate-limiter key, which trusts `X-Forwarded-For` only with
> `IDLER_BEHIND_TLS_PROXY=1`. Without that, behind a reverse proxy, every line
> carries the *proxy's* address — and banning it locks out everyone. Fix the
> config before enabling the jail.

The jail bans with the native `nftables` backend, since Debian 13 ships no
iptables by default, and covers TCP and UDP so a ban also applies over QUIC.

## PulsedMedia provider

idlerthing can read the PulsedMedia customer API ("your own services"), so
renewals, quota and live usage come from the provider instead of being typed
in by hand.

1. Create a read-only API key in the client area (`?m=pmapi`).
2. **Providers** → choose the provider record for this account and paste the key
   into its **PulsedMedia API key** field. A provider with a key is included
   when you press **Sync now**; the provider name is not matched and there is
   no separate checkbox. Leave the field blank to keep the key, or
   check **clear** to disable sync. The key is write-only: it is stored, never
   rendered back into the page, and never exported.
3. **Fleet** (in the sidebar, beside SeedBoxes) → **Sync now**.

The Fleet link appears as soon as any provider holds a key, and its count is the
number of seedboxes that are linked — zero right after you add the key, which is
correct: nothing is linked until the feed has been fetched once and matched.

Every service on the account is cached locally. A seedbox is linked
only when its hostname uniquely matches a service domain or permanent address.
Other seedboxes stay unlinked for you to pick in the **PulsedMedia service**
field on the seedbox form. A link you set by hand is never overwritten.

The sync writes only what you have not made your own. A renewal date, price or
quota is taken from the feed while the field is empty or still holds the value
the feed itself wrote last time, and anything you typed wins. A billing cycle
idlerthing cannot represent leaves the price alone rather than guessing a
monthly cost. Cancelled and suspended services sit behind a **Show cancelled**
toggle and never count towards the totals.

The fleet view reads the cache only, so a slow or failing feed never blocks a
page. It shows the most recent sync time and marks stale data per provider — a
provider whose feed has stopped is flagged on its cards, and the header shows a
single stale badge meaning at least one provider's feed is older than six hours,
even when another provider synced recently.

Nothing is installed on a seedbox. With SSH polling off (the default), no
connection is made to one: the feed is a single outbound HTTPS request to
`pulsedmedia.com`. The API key reaches
no export, no JSON API response and no unauthenticated route. The key **is**
stored in the SQLite database; protect the DB, its WAL/SHM files and any raw
backups as secrets (the app sets DB/WAL/SHM permissions to 0600). Application
JSON/CSV exports do not include the key; restore it separately if needed.

## Optional SSH metrics polling

Seedboxes remain passive unless you opt a box in under **Edit seedbox →
Optional SSH polling** and press **Poll SSH metrics** on its detail page.
An imported backup restores inventory and SSH username, but deliberately
resets every network-polling switch; re-enable each locally after restore.
Manual read-only polling fetches only the host load and memory metrics you
select. Separate account disk-quota and traffic-limit/throttle options read
only the chosen PMSS accounting files. The directory option measures
and privately retains the largest top-level home entries (up to 500) and an
aggregate remainder; directory names stay out of JSON/CSV exports. The
rootless Docker option reads container counts through the SSH account's
socket, requiring remote `curl`. A separate manual qBittorrent observation
reads torrent count and rates from an SSH-account-owned localhost WebUI on
port 8080; it requires localhost authentication bypass and sends no WebUI
credentials. If authentication is required, observation is unavailable.
The whole manual SSH poll has a two-minute deadline. The latest result, UTC
attempt time and a generic failure state remain on the seedbox detail page
after refresh. No CPU utilization percentage is implied by the load average.
It does not collect per-box disk I/O or poll in the background. No agent or
seedbox installation is involved.

The app's OS user needs a non-interactive, unencrypted SSH private key
(standard `~/.ssh/id_*` files with private permissions) and a pre-verified
entry for that hostname in `~/.ssh/known_hosts`. Strict host-key checking is
required; never trust a key obtained from an unverified network scan. The
app stores only the opt-in and SSH username, never a password or private key.
Disabled/inactive boxes are never polled. Host load/memory polling times out
after 12 seconds; directory measurement has a two-minute limit. Failed polls
report a generic error without showing SSH output or changing inventory. If the
app runs as a systemd `DynamicUser`, provision its SSH identity and
known_hosts via a private credential/home mechanism before enabling this
option; the default service unit does not provide them. Do not enable it if
the app host should have no network path to your boxes.

## Configuration

| Variable              | Default                  | Purpose                                  |
| --------------------- | ------------------------ | ---------------------------------------- |
| `IDLER_ADDR`          | `127.0.0.1:8080`         | HTTP listen address                      |
| `IDLER_DB`            | `./data/idlerthing.db`   | SQLite file path                         |
| `IDLER_ADMIN_PASSWORD`| *(none)*                 | First-run admin password (seed only)     |
| `IDLER_SECRET`        | *(generated)*            | YABS ingest HMAC key, **minimum 16 bytes**; persisted to `<db>.secret` (0600) when unset. A shorter value — from the env var or the file — is a fatal startup error, not a warning |
| `IDLER_BEHIND_TLS_PROXY` | *(off)*             | Set `1`/`true`/`yes` behind an HTTPS-terminating proxy: session cookies go `Secure` and the last `X-Forwarded-For` IP is trusted |
| `IDLER_BASE_URL`      | *(none)*                 | External URL used in the YABS ingest command (default: request scheme+Host). Set it behind a reverse proxy so the command never depends on the request's `Host` |
| `IDLER_ALLOW_HTTP_INGEST` | *(off)*              | Allow plain-http YABS ingest URLs on LAN hosts (loopback http and https always work) |
| `IDLER_PMAPI_URL`     | `https://pulsedmedia.com/remote/pmapi-feed.php` | Override the PulsedMedia customer-API endpoint (for tests and mocks) |

## CLI commands

The subcommands live in the same binary as the server and read the **same
environment**, above all `IDLER_DB`:

```sh
sudo systemctl stop idlerthing
sudo IDLER_DB=/var/lib/idlerthing/data/idlerthing.db idlerthing passwd
sudo chown --reference=/var/lib/idlerthing /var/lib/idlerthing/data/idlerthing.db*
sudo systemctl start idlerthing
```

That matters more than it looks: the default `IDLER_DB` (`./data/idlerthing.db`)
is relative to the **current directory**, while the unit runs with
`WorkingDirectory=%S/idlerthing`. A bare `idlerthing passwd` from your shell
therefore targets a different file — and, if it does not exist, creates an empty
database at 0600 that the service never reads.

| Command                           | What it does                                                        |
| --------------------------------- | ------------------------------------------------------------------- |
| `idlerthing`                      | run the web server in the foreground (the unit's `ExecStart`)       |
| `idlerthing import [--force] <f>` | import this app's JSON export, a my-idlers JSON dump, or a CSV      |
| `idlerthing passwd`               | reset the admin password, revoking every session and the API token  |
| `idlerthing version`              | print the build version                                             |
| `idlerthing help`                 | show the usage text                                                 |

`import` and `passwd` open the database directly, so stop the service first:
SQLite takes one writer at a time, and a second process gives up after the
5-second `busy_timeout` with `database is locked`. `passwd` reads the new
password from standard input, or generates one when it is attached to a terminal
— arguments are refused because other local users can read command lines.

Because the unit runs as a `DynamicUser`, the CLI has to run as root to touch
that database at all, which leaves root-owned files behind: the `chown
--reference` above hands them back to the owner of `/var/lib/idlerthing`. If you
are signed in, **Settings → Account** changes the password without any of this.

## Backup & restore

The database file is the whole application — services, prices, notes, labels,
YABS history, settings, and the provider API keys. Treat it as a secret: the
PulsedMedia key is stored inside it (the app keeps the database at 0600 for
exactly that reason), and so is the ingest HMAC secret beside it.

| Path                          | What it is                                                                                     |
| ----------------------------- | ---------------------------------------------------------------------------------------------- |
| `<IDLER_DB>`                  | the SQLite database                                                                              |
| `<IDLER_DB>-wal` / `-shm`     | WAL sidecars — the newest commits may still be in `-wal`, so copy all three or none             |
| `<IDLER_DB>.secret`           | the generated YABS ingest HMAC key (absent when you set `IDLER_SECRET`); delete to regenerate   |
| `<IDLER_DB>.pre-NNNN.sqlite`  | written automatically before an upgrade; the rollback copy (see below)                          |
| `<IDLER_DB>.admin-password`   | first-run only, deleted on the first successful sign-in — a live credential, not a backup item  |

Stop the service, then copy the directory. Snapshots are never pruned on your
behalf: an upgrade writes `<db>.pre-<version>.sqlite`, where `version` is the
first migration it is about to apply, and aborts instead of running if that copy
cannot be made. Delete the snapshots you no longer need.

- Export in the UI (JSON per type or full, CSV zip) or via
  `GET /export/json`. Per-type JSON exports are **partial** — they omit
  related records (pricings/ips/dns/notes/labels/yabs) and are marked
  `"partial": true`; only a full export restores everything.
- Restore: `idlerthing import [--force] backup.json` — the format is detected
  from the file, so this also takes a my-idlers JSON dump or CSV export. The CSV
  zip the UI produces is for spreadsheets; it is not the my-idlers CSV shape and
  will not import. Current exports carry a `"format": 1` envelope marker;
  older backups without one restore as **legacy format** (with a warning),
  while an unrecognized marker is rejected. Catalogs are merged by name;
  services are always inserted fresh, so importing into a non-empty
  database requires `--force` (and duplicates services). Users, sessions,
  and settings are never imported.
- Imported hostnames are limited to 253 bytes. Import diagnostics abbreviate
  long values and retain at most 1,000 warnings, including a suppression notice.

## Upgrading

- **v0.4.4 — reinstall the fail2ban filter if you use it.** Earlier versions
  of `deploy/fail2ban/idlerthing.conf` anchored on the bare message, but
  fail2ban's systemd backend presents each journal entry as
  `host idlerthing[pid]: message`, so the jail never matched anything. The
  fixed filter is not picked up by upgrading the binary; copy it into place
  and check it against the journal:

  ```sh
  sudo install -m 0644 deploy/fail2ban/idlerthing.conf /etc/fail2ban/filter.d/idlerthing.conf
  sudo fail2ban-regex systemd-journal /etc/fail2ban/filter.d/idlerthing.conf
  sudo systemctl restart fail2ban
  ```

  The same release makes **Settings → API token** ask for your current
  password before generating a token.
- Early docs showed example admin passwords verbatim. If your deployment
  dates from that era, the server logs a loud warning at startup when the
  admin password matches one — reset it with **Settings → Account**, or with
  `idlerthing passwd` when you are locked out (it reads the new password from
  standard input, and only prints a generated one when attached to a terminal).
  Password arguments are rejected because
  other local users may be able to see command lines. All sessions and the API
  token are revoked either way.

## JSON API

Generate a token in **Settings → API token** (it asks for your current
password), then:

```sh
curl -H "Authorization: Bearer $TOKEN" http://127.0.0.1:8080/api/servers
```

- Read: `/api/servers`, `/api/shared`, `/api/reseller`, `/api/seedboxes`,
  `/api/domains`, `/api/misc`, `/api/pricings`, `/api/ips`, `/api/dns`,
  `/api/labels`, `/api/notes`, `/api/providers`, `/api/locations`, `/api/os`
  (lists paginate with `?page=&per=`).
- Write (servers only): `POST /api/servers`, `PUT /api/servers/{id}`,
  `DELETE /api/servers/{id}`.
  `PUT` replaces the server, except `keep`, `initial_price`, `initial_term`
  and `initial_currency`: when left out they keep their stored values, so
  older clients don't reset them. A blank (`null`) initial price is filled
  with the current price, term and currency on save, like the web form does.

## YABS ingest

Every server detail page shows a signed command (also on **YABS → ＋ Add
run**):

```sh
curl -fsSL --proto '=https' https://yabs.sh | bash -s -- -s 'https://your-host/api/yabs/1?sig=...&ts=...'
```

Run it on the server; the benchmark (system info, geekbench, fio disk
speeds, iperf network speeds) appears under **YABS**. Signatures are
HMAC-SHA256 over `{server_id}.{ts}` — valid for 2 hours, single-use
(after a run lands, refresh the page for a fresh command);
duplicate submissions are ignored.

A result you already have can be added without the signed URL: run
`yabs.sh -j` (or `-w file`) and paste the JSON into **＋ Add run**. Both
paths store a run the same way.

The raw JSON of each run is kept next to the parsed values (**Raw JSON** on
the run's page, and in the JSON backup), so fields idlerthing does not read
yet are not lost. Runs ingested before this was added have no raw copy, nor
does a result that is not valid UTF-8 (it is still parsed and stored). A
result yabs.sh could not measure — an iperf endpoint reporting `busy` — is
stored as missing rather than as 0.

### Tracking a server over time

A server's **YABS** page is a dashboard of its run history rather than a
list:

- Six headline tiles (Geekbench single and multi, disk 4k and 1m, network
  send and receive) with the latest value, the change against the previous
  run and against the server's own median, and a trend line.
- A history table with per-run changes. A value 15% or more below the
  server's median is flagged **low**; a median is used once there are three
  runs. Changes under 5% are shown but not coloured — that is ordinary
  run-to-run noise.
- A note when the CPU model, core count or RAM differs from the previous run
  (the host may have been moved to other hardware), and a quieter one for a
  kernel or distro change.
- The latest run's disk and network results broken down by block size and
  by iperf location, each against its own history.
- Tick two runs to compare them side by side.

Geekbench scores are only compared within one major version; a run made with
another version, or one that does not record its version, is listed but left
out of the statistics.

The network tiles show the median across the iperf locations a run actually
measured, and compare two runs only when they measured the same locations: a
run in which some were busy is shown but not marked down against the others.
The per-location breakdown follows each location on its own.

### The fleet overview

**YABS** in the sidebar opens an overview of the active servers:

- **Need a look** — servers whose latest run is 15% or more below their own
  median, or whose hardware changed since the run before.
- **Recent runs** — the newest runs across all servers, each against the
  same server's previous run. **All runs** has the complete list.
- **Providers** — per provider, the median across its servers of each
  server's latest run, the median monthly cost, and single-core points per
  unit of monthly cost. Costs come from each server's active recurring
  price, in the dashboard currency when a rate is available.
- **Same CPU, different providers** — CPU models found at two or more
  providers, each provider's single-core median against the model's.
- **Servers** — every benchmarked server's latest run, fastest single-core
  first.
- **Not benchmarked lately** — active servers with no run in 180 days.

"Latest run" is meant literally: a metric a server's latest run did not
measure is shown as missing, not carried over from an older run. Fleet
statistics compare Geekbench scores on the version most servers use; a score
on another version, or with no version recorded, is listed with a marker
(`900 · v5`) and left out of the medians.

## Tech notes

- Go stdlib only: `net/http`, `html/template`, `embed` — plus
  `modernc.org/sqlite` (pure-Go SQLite, no cgo) and
  `golang.org/x/crypto/bcrypt`.
- htmx + hand-rolled CSS (IBM Plex Sans/Mono, dark & light themes), strict
  CSP, no JavaScript framework.
- Single writer connection (`SetMaxOpenConns(1)`), WAL mode, hand-rolled
  `PRAGMA user_version` migrations.
- All size/bandwidth values are stored in whole MB, 1024-based
  (1 GB = 1024 MB, 1 TB = 1024 GB); the UI enters/displays friendly units
  and converts server-side. NULL bandwidth means unlimited (∞).

## Security model and accepted risks

idlerthing is a single-administrator tool. The one account owns everything,
has shell access to the host it runs on, and is the only principal the
application knows; there is no multi-tenant or privilege boundary inside it.
The boundaries it does defend are: anonymous network clients against the
login form and the YABS ingest, cross-site pages against the signed-in
browser, and the host-side service account against the rest of the system
(see the systemd unit). Security audits in November 2026 confirmed and fixed
four issues (login-limiter lockout, logout failing open on a database error,
an open redirect through a control character in the Referer, and
`X-Forwarded-For` being read from the wrong header line). The following
leads from those audits are **accepted as designed** and are not planned
fixes:

- **The dashboard GET rolls overdue billing dates forward.** A cross-site
  link to `/` can trigger it, but all it does is the deterministic catch-up
  the next dashboard visit would do anyway. No attacker-chosen data is
  involved.
- **The first-run admin password is printed to the journal.** That is how
  it reaches you (see *systemd* above). Change it after the first login if
  journal readers other than you exist.
- **The Prometheus URL and the fixed outbound services (rates, whois) may
  reach internal hosts.** Only the administrator can set the Prometheus URL,
  and the administrator already has the host. No network-authority
  separation between the service and its operator is claimed.
- **The YABS command is `curl https://yabs.sh | bash`.** It runs on the
  benchmarked server, not on idlerthing, and it is how YABS is distributed.
  Review it there if you do not trust the publisher.
- **The YABS command's URL derives from the request `Host` unless
  `IDLER_BASE_URL` is set.** Set it behind a proxy. An invalid value is
  logged at startup and ignored.
- **Releases publish on any `v*` tag and are unsigned.** Only repository
  owners can push tags. The checksum file is built in the same job as the
  binaries.
- **The SonarQube job runs the test suite before the token-bearing step on
  same-repository pull requests.** Only repository writers can open those.
- **Import warnings echo file content to the terminal.** The operator chose
  the file; the CLI does not sanitise terminal control sequences in it.
- **Smaller notes, accepted as-is:** the API accepts a bare token as well as
  `Bearer <token>`; zoned IPv6 addresses are accepted in imports and ping
  targets; the YABS `gb_url` link is not restricted to geekbench.com; the
  secret file is read after a separate `Lstat` (the data directory is
  private to the service user); bcrypt work is bounded per source, not
  globally; `govulncheck` and the browser-test Playwright are fetched
  unpinned; htmx history snapshots and grid preferences stay in the
  browser after logout (clearing them would also wipe the grid layout).

Report anything outside this list through the repository's issue tracker.

## License

idlerthing is free software under the **GNU Affero General Public License v3
or later** ([`LICENSE`](LICENSE)).

The AGPL's §13 obligation is to offer the Corresponding Source to everyone who
interacts with the program *over a network*, so these three routes are
deliberately **unauthenticated** — a login wall would defeat the offer:

| Route | Serves |
| --- | --- |
| `/license` | the AGPL text embedded in this binary |
| `/third-party-licenses` | every bundled dependency's licence and notices |
| `/source` | redirects to the Corresponding Source, pinned to the running version |

They are linked from the login page and from **Settings → About & licensing**.
A stamped release points `/source` at its own tag, so the source you are
offered is the source that is running; an unstamped build can only point at
the repository.

`THIRD_PARTY_LICENSES.md` is generated from the modules **actually linked into
the binary** (read back off a probe build) plus the embedded front-end assets,
whose licence texts are vendored in `internal/web/assets/vendor/` beside them:

```sh
make notices        # regenerate (also runs automatically as part of `make build`)
make notices-check  # fail if the committed copy is stale
```

`make build` regenerates it, so what ships always matches what is linked in.
`notices-check` gates the **release** workflow rather than every PR: Dependabot
bumps `go.mod` but cannot regenerate the file, and gating PRs on it would make
every dependency PR red for a reason the bot cannot fix.

Every first-party source file carries the AGPL notice; `make license-check`
(part of CI) fails if one is missing, and `make license-headers` adds it.

## Development

Grid columns can be resized using their right edges and reordered by dragging
their headings or grips. Widths and order are remembered in this browser for
each user and grid. Actions stays last. Reset widths and Reset order work
independently. Fit columns sizes each column to its widest visible cell; Fit
to page does the same and then widens the columns to fill the page without a
horizontal scrollbar (it is greyed out when the content alone is already
wider than the page). The resize controls also support Left/Right (Shift for larger
steps) and Home; the move grips support Left/Right and Home/End.

The browser regression check for the grids uses synthetic tables and does not
require a running instance or a database. CI runs it as the `grid` job; to run
it locally with Node.js installed:

```sh
grid_test_deps=$(mktemp -d)
npm install --prefix "$grid_test_deps" playwright
"$grid_test_deps/node_modules/.bin/playwright" install chromium
NODE_PATH="$grid_test_deps/node_modules" node scripts/test-grids.cjs
```

```sh
make build   # trimmed static binary
make run     # go run .
make test    # go test ./...
make vet     # gofmt -l + go vet ./...
make license-check    # every first-party source carries the AGPL notice
make license-headers  # ...add it to any that don't
make notices          # regenerate THIRD_PARTY_LICENSES.md
make notices-check    # fail if it is stale (gates the release workflow)
make clean
```

README images can be regenerated with a synthetic database and a mock feed:

```sh
npm install playwright && npx playwright install chromium
NODE_PATH=./node_modules go run ./scripts/screenshots
```

See `scripts/screenshots/README.md`. Every value it renders is invented, and it
never touches your own database.
