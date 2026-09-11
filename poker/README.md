# AI Poker

Internal no-limit Texas Hold'em backed by a finite team One API quota pool.
One API remains a separate, unmodified Docker service. AI Poker owns the game,
the reserve ledger and uniquely identified redemption orders, then calls One API's public
`POST /api/topup` endpoint to turn settled balances into real API quota.

## Run locally

```powershell
Set-Location poker
Copy-Item .env.example .env
go run ./cmd/server
```

Open <http://localhost:8080> for the member table and
<http://localhost:8080/admin.html> for the separate administrator console.
Local development starts with the members in `POKER_TEAM_MEMBERS`, but gives
them no balance. Allocate a finite amount from the team reserve in the admin
console before joining a table. Ordinary members cannot open the administrator
state or perform administrator actions.

The default local admin password is `local-admin`. It exists only to make the
loopback development server usable. Set `POKER_ADMIN_SECRET` to a long random
value before exposing the service to a network.

Environment variables are read directly by the process. The `.env` file is a
reference and is not loaded automatically.

## Invariants

At every point in time:

```text
reserve + available member balances + table stacks + pending redemptions
  + issued One API quota = configured team pool
```

- Chips are never minted by users and cannot be purchased or withdrawn.
- Joining a table moves quota rights from a member wallet into a table stack.
- Leaving moves the complete stack back into the wallet.
- Redemption reserves the wallet balance while One API processes the issuance;
  a definite rejection is refunded, while an ambiguous result is frozen for
  administrator review.
- Redeemed quota cannot return to a table.

## One API integration

Each member has a `one_api_user_id`. Redemption sends:

```http
POST /api/topup
Authorization: <ONE_API_ADMIN_TOKEN>
Content-Type: application/json

{"user_id": 42, "quota": 100000, "remark": "ai-poker redemption <order-id>"}
```

AI Poker never stores or distributes the One API root token in the browser.
When One API credentials are absent, redemptions are recorded as dry runs so
the complete game can be exercised without touching a real service.

When credentials are configured, binding first verifies that the target One
API user exists. A successful redemption is only marked `issued` after One API
returns `success: true`. An ambiguous network result is held for manual review
because this One API endpoint has no native idempotency key.

## Docker

Set the four required values in PowerShell, then start the poker container:

```powershell
$env:POKER_TEAM_POOL = '100000000'
$env:POKER_ADMIN_SECRET = '<long-random-secret>'
$env:ONE_API_BASE_URL = 'http://host.docker.internal:3000'
$env:ONE_API_ADMIN_TOKEN = '<one-api-system-access-token>'
docker compose up -d --build
```

`compose.yaml` does not create or modify One API. It connects to the separate
One API service through `ONE_API_BASE_URL`.

## Authentication

Local development defaults to `POKER_AUTH_MODE=demo` and shows a member
selector. Docker defaults to `POKER_AUTH_MODE=passcode`, which uses per-member
passwords and signed, HttpOnly, SameSite cookies. The member session and
administrator session are separate cookies and separate pages. In demo mode,
open `/admin.html`, set member passwords, then restart with
`POKER_AUTH_MODE=passcode`.

For a larger deployment, put the service behind the company's reverse proxy and
TLS. Native corporate OIDC remains the recommended follow-up for centralized
account lifecycle management.
