# AI Poker

Internal no-limit Texas Hold'em. The service owns the game, the chip ledger and
the seats. Chips are play money held in a finite team pool: an administrator
hands them to members, members buy in to a room, and leaving a room returns the
stack to the wallet. Chips cannot be purchased, sold or redeemed for anything.

## Run locally

```powershell
Set-Location poker
Copy-Item .env.example .env
go run ./cmd/server
```

Open <http://localhost:8080> for the member lobby and
<http://localhost:8080/admin.html> for the separate administrator console.
Members land in a lobby of joinable rooms and never pick a seat: joining a room
assigns the lowest free seat and takes the member's whole wallet to the table.
A fresh installation is empty — no accounts and no rooms — so the first member
either registers themselves or is added from the admin console, and the first
room is created there too. Allocate chips from the team pool in the admin
console before joining a room. Ordinary members cannot open the administrator
state or perform administrator actions.

The default local admin password is `local-admin`. It exists only to make the
loopback development server usable. Set `POKER_ADMIN_SECRET` to a long random
value before exposing the service to a network.

Environment variables are read directly by the process. The `.env` file is a
reference and is not loaded automatically.

Export `.env` before starting the server, so the configured data directory and
admin secret always take effect:

```bash
cd poker
set -a; . ./.env; set +a
./ai-poker.exe
```

Starting the binary without those variables silently falls back to the built-in
defaults: data directory `./data` and admin secret `local-admin` (which the
service refuses to use unless it listens on loopback). That mismatch is the
usual cause of "the admin password is rejected".

## Invariants

At every point in time:

```text
reserve + available member chips + table stacks + chips in locked bets
  = configured team pool
```

- Chips are never minted by users and cannot be purchased, withdrawn or redeemed.
- Administering chips moves them from the team reserve into a member wallet.
- Joining a room moves the member's whole wallet into a table stack.
- Leaving moves the complete stack back into the wallet.
- A member whose stack reaches zero loses the seat at settlement; the chips are
  gone, not refunded.

## Accounts and authentication

All deployments use `POKER_AUTH_MODE=passcode`. Members enter an account name
and password on the login page; identities are loaded from SQLite and sessions
use signed, HttpOnly, SameSite cookies. The member session and administrator
session are separate cookies and separate pages. Switchable demo identities are
not supported. Open `/admin.html` to create accounts, set member passwords and
allocate chips.

Data visibility is split by role. `GET /api/bootstrap` returns only the caller's
own profile and the tables; team pool totals and the team roster are
deliberately absent from that response and are served solely by
`GET /api/admin/state`. `TestMemberBootstrapDoesNotExposeAdminData` guards this
boundary in both directions.

## Data

Persistent data is stored in `POKER_DATA_DIR/poker.db`. On the first start after
upgrading, an existing `state.json` is imported automatically and retained as a
legacy backup; subsequent reads and writes use SQLite.

Databases created by earlier versions still contain a `one_api_user_id` column
and outstanding redemption orders. Both are retired on start: the column is no
longer read or written, the unique index is dropped, and any chips held in an
unfinished order are returned to the member wallet while already issued quota
returns to the team reserve. The conservation invariant therefore holds across
the upgrade.

## Backups

The service snapshots its database itself: once at startup and then every
`POKER_BACKUP_INTERVAL` (default `24h`), keeping the newest `POKER_BACKUP_KEEP`
(default `7`) files in `POKER_BACKUP_DIR` (default `<data dir>/backups`).

Snapshots use `VACUUM INTO`, so each one is a consistent, self-contained SQLite
file with no WAL sidecars — taken while hands may be in progress, and complete
enough to open directly.

```bash
ls data/backups            # poker-20261123-234458.db
```

To take one right before an upgrade, restart the service: the startup snapshot
is written before the first hand is dealt. Disable the loop with
`POKER_BACKUP_KEEP=0`.

Restore:

```bash
docker compose stop ai-poker
cp data/backups/poker-20261123-234458.db data/poker.db
rm -f data/poker.db-wal data/poker.db-shm   # stale WAL would replay over the copy
docker compose start ai-poker
```

Keep `POKER_BACKUP_DIR` outside `./data` if losing the volume is the risk you
want to cover (mount it separately); by default the snapshots live inside the
volume, which protects against bad writes but not against deleting the volume.

## Docker

Set the required values in PowerShell, then start the poker container:

```powershell
$env:POKER_TEAM_POOL = '100000000'
$env:POKER_ADMIN_SECRET = '<long-random-secret>'
$env:POKER_SESSION_SECRET = '<another-long-random-secret>'
docker compose up -d --build
```

For a larger deployment, put the service behind the company's reverse proxy and
TLS. Native corporate OIDC remains the recommended follow-up for centralized
account lifecycle management.

## Front end

The whole UI lives in `web/` as plain HTML/CSS/JS with no build step. It is a Go
package (`web/embed.go`) only because `//go:embed` cannot reach outside its own
directory; the HTTP layer just consumes an `fs.FS`, so it never knows which
files exist.

Three ways to run it:

| Mode | How | When |
| --- | --- | --- |
| Embedded (default) | `go build` bakes `web/` into the binary | production, single-file deploy |
| Disk | `POKER_WEB_DIR=./web ./ai-poker` | editing pages: refresh the browser, no rebuild |
| Separate host | nginx serves `./web`, `/api` and `/events` proxied to the service | front end versioned and released on its own |

Split deployment keeps one origin, so the session cookie stays `SameSite=Strict`
and SSE needs no CORS work:

```bash
docker compose --profile split up -d --build
# http://localhost:8081 → nginx (./web), proxying /api and /events to ai-poker:8080
# plain `docker compose up -d` still starts only the Go service on :8080
```

Only if the UI must live on a *different* origin, set `window.POKER_API_BASE` in
the HTML to the service origin; requests then switch to `credentials: include`,
which also requires loosening the cookie (`SameSite=None; Secure`), a CORS
allow-list with credentials, CSRF protection, and widening the `connect-src`
directive of the CSP set in `internal/httpapi/server.go` (see `SameSite` and
`Content-Security-Policy`). Same-origin hosting avoids all
of that and is the recommended shape.
