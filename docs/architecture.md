# Holler architecture

How Holler is built: the parts, the tech stack, and how they run. The data model and
message formats are in [data-model.md](data-model.md).

---

## Overview

```
          phone / laptop (host)                     phones (viewers)
        ┌────────────────────────┐              ┌──────────────────────┐
        │ Holler PWA — host view │              │ Holler PWA — viewer  │
        │  speech recognition    │              │  view (/j/<id>)      │
        └───────────┬────────────┘              └──────────┬───────────┘
   HTTPS: create session,                                  │ WebSocket: subscribe
   publish, viewer count                                   │
                    ▼                                      ▼
        ┌──────────────────────────────────────────────────────────────┐
        │ edge proxy (Caddy): HTTPS, one origin, load balancing        │
        └───────┬──────────────────────────────────────┬───────────────┘
   /, /auth,    │                                      │ /connection/websocket
   /api         ▼                                      ▼
        ┌──────────────────────┐  server API   ┌──────────────────────┐
        │ holler (Go) × N      │  (internal    │ Centrifugo × N       │
        │ • serves the PWA     │   port, key)  │ pub/sub; keeps the   │
        │ • /auth: sign-in     ├──────────────▶│ last message per     │
        │ • /api: sessions,    │  publish,     │ channel; counts      │
        │   publish for host   │  presence     │ connections          │
        └───────┬──────────────┘  stats        └──────────┬───────────┘
                │ OIDC                                    │
        ┌───────▼──────┐                           ┌──────▼──────┐
        │  Pocket ID   │ login provider            │    Redis    │ shared by all
        └──────────────┘ (own hostname)            └─────────────┘ Centrifugo nodes
```

The app is served from **one origin**: the edge proxy sends WebSocket traffic to
Centrifugo and everything else to holler. The host never connects to Centrifugo: it
sends each encrypted message to holler, which checks it's the session's host and
publishes it through Centrifugo's server API (data-model section 6 says why). So there's no CORS setup and one URL in the
QR code. The login provider is the exception: it has its own hostname, and only hosts
ever visit it.

holler and Centrifugo can run as **several copies** (`× N`). Redis and Pocket ID run
as one each. The demo runs one copy of everything, but nothing assumes that. See [Scaling](#scaling).

Transcript messages are **encrypted end to end**. The host's browser makes a key for
each session and puts it in the QR link after `#`, which browsers never send to a
server. holler and Centrifugo pass on encrypted messages they can't read. Details are
in data-model section 4.

---

## Components

### 1. Holler PWA (`web/`)

One app with two views:

| Route      | View   | Does                                                       |
|------------|--------|------------------------------------------------------------|
| `/`        | Host   | Sign in, start a session, show the QR code, run the provider, publish |
| `/j/<id>`  | Viewer | Subscribe and show the transcript live                     |

Internal structure, with each boundary from the data model as its own folder:

```
web/src/
  lib/
    protocol/      Session, Segment, HostMessage, WireMessage types (shared by host and viewer)
    crypto/        session key, encrypt and decrypt messages (Web Crypto)
    transport/     HostTransport, ViewerTransport interfaces
      centrifugo/  the demo adapters
    provider/      TranscriptionProvider interface
      lorem/       LoremProvider stub (demo text)
      webspeech/   WebSpeechProvider: the browser's speech recognition
    transcript/    segment store: apply updates, merge to one publish per 250 ms
  routes/
    host/          host UI
    viewer/        viewer UI
```

Only `transport/centrifugo/` imports the Centrifugo client library. Only the host
route creates a provider. The UI depends on the interfaces, never on the adapters.
Transports only ever handle encrypted messages; `crypto/` is the only code that
touches the key.

### 2. holler server (`server/`)

A small Go service, compiled to one binary with the built PWA inside it.

- **Serves the PWA**, with `index.html` for `/` and `/j/<id>`. Other paths must name a
  file: directories are never listed, and anything else is a 404.
- **Host sign-in** under `/auth/*` (section 4 below).
- **`POST /api/sessions`**, **`POST /api/sessions/{id}/messages`** and
  **`POST /api/sessions/{id}/viewers`**: require a signed-in host; see data-model
  section 6. No database: the host secret is an HMAC of the session ID and user ID.
  holler passes the host's encrypted messages to Centrifugo's server API and asks it
  for the viewer count. It never receives the session's title or language.
- **In dev mode only, proxies `/connection/websocket`** to Centrifugo. In production
  the edge proxy routes it, and holler isn't on the path of any WebSocket.
- **Calls Centrifugo's server API** at `HOLLER_CENTRIFUGO_API_URL` with
  `HOLLER_CENTRIFUGO_API_KEY`, with a 5 s timeout and without following redirects, so
  the key only ever goes to that address.
- **`GET /healthz`** for deploy checks.

It never reads or stores transcript messages, and it couldn't: it never has the key.
It checks only a message's shape (version, IV and ciphertext sizes) and passes on
exactly `{v, iv, ct}`.
Every response carries security headers: CSP, HSTS, `X-Content-Type-Options: nosniff`,
`frame-ancestors 'none'`, and `Referrer-Policy: no-referrer`. The last is a backstop
so the link, with its key, is never sent to another site. The CSP allows scripts and
styles from holler's own origin only (dev mode also allows inline styles, which Vite
uses). HSTS is left off when the public URL is `localhost`, because HSTS applies to a
whole host, so it would also force HTTPS on the dev server.

holler refuses to start if a key is missing, too short or the wrong kind, and says
which variable is wrong without printing its value. It reads request bodies up to
64 KiB and refuses larger ones. Its request log has the method, path, status, size and
time only: never headers, cookies, the query string or bodies. It adds the client IP
only if `HOLLER_LOG_CLIENT_IP=true`.

### 3. Centrifugo

An off-the-shelf real-time server, run from its official Docker image with a config
file kept in the repo (`deploy/centrifugo/config.json`). It is the only part that
handles transcript traffic, and it only sees encrypted messages. Its setup is in
data-model section 6.

It listens on two ports. **8000** serves only WebSockets and is the one the edge
proxy routes to. **9000** is internal: the server API, which needs a key, and the
health check. No client may publish, read presence or read history, and Centrifugo
accepts no tokens: viewers connect anonymously, and only holler publishes.

It uses its **Redis engine**: Redis carries messages between Centrifugo nodes and
holds each channel's last message and the presence data. A message holler publishes
through one node reaches viewers on every node. Redis only holds short-lived data (2 hours
at most), so it needs no backups.

### 4. Host sign-in (OIDC)

Hosts sign in with **OpenID Connect**. The Go server uses only standard OIDC, so the
provider is configuration (issuer URL, client ID, client secret), not code. The demo
runs **Pocket ID**, a small self-hosted provider where users sign in with passkeys.

The Go server handles the whole login ("backend for frontend"). Login tokens never
reach browser JavaScript.

```
GET  /auth/login      redirect to the provider (authorization code flow with PKCE)
GET  /auth/callback   check the provider's response, set the login cookie, go to /
POST /auth/logout     clear the login cookie
GET  /api/me          { userId, name } for the signed-in host, or 401
```

- **Login cookie** (`__Host-holler-login`): signed (HMAC-SHA256) and encrypted
  (AES-256), `HttpOnly`, `Secure`, `SameSite=Lax`, valid for 12 hours. It holds the user
  ID and display name. No server-side session store. New cookies use the first key in
  `HOLLER_COOKIE_KEYS`; any key in the list can read one, so old cookies keep working
  during key rotation until their key is removed.
- **Cross-site requests:** every request other than `GET`, `HEAD` and `OPTIONS` must
  carry an `Origin` header equal to holler's own origin, or it gets `403`. A missing
  `Origin` is refused too: browsers always send one on such requests.
- **Login in progress** (`__Host-holler-flow`): the `state`, `nonce` and PKCE verifier
  are kept in a signed, encrypted cookie that lasts 10 minutes, not in memory, so any
  holler instance can finish a login another one started. The callback clears it
  whatever the outcome, so each login can finish only once. Each cookie's name is part
  of its signature, so one can't be passed off as the other.
- **Provider discovery:** holler fetches the provider's discovery document and keys on
  the first sign-in, not at startup, so it starts even while the provider is down. If
  `OIDC_*` isn't set at all, holler starts with sign-in off and logs a warning;
  `/auth/login` answers `503`. Setting only some of the three is a config error.
- **Failed sign-ins** get a generic error page. The reason goes to the log, without
  codes, tokens or cookie values.
- **What the host UI does:** on load, it calls `/api/me`. On a `401` it shows
  "Sign in", which links to `/auth/login`.
- **Viewers** never sign in and never touch `/auth`.
- **Who can host:** any user the provider lets sign in. In Pocket ID that's the users
  an admin has added, so the provider decides who can host. This is a v1 shortcut:
  after the demo, hosting is tied to a customer's license
  ([fast-follow.md](fast-follow.md) section 1).
- **User ID:** the provider's issuer plus its `sub` claim, as `<iss>#<sub>`, because a
  `sub` is only unique within one provider. An issuer URL can't contain `#`, so the
  first `#` always separates the two.

### 5. Edge proxy (Caddy)

Caddy sits in front of everything. It provides HTTPS with automatic certificates,
routes `/connection/websocket` to Centrifugo and everything else to holler, and
balances load across the copies of each. Its config is kept in the repo
(`deploy/caddy/Caddyfile`).

- **Only `/connection/websocket` reaches Centrifugo.** Its other endpoints, its server
  API and its health check are never routed, so holler answers those paths with a 404.
- **Each copy is its own upstream.** Caddy looks up `holler` and `centrifugo` in
  Docker's DNS every 5 s (`dynamic a`), so `--scale` needs no config change. holler is
  balanced round robin, and Centrifugo by fewest open connections, because WebSockets
  are long-lived.
- **Failed copies are skipped.** A stopped copy leaves Docker's DNS. A copy that
  refuses a connection, or accepts it and doesn't answer in time (5 s for Centrifugo,
  8 s for holler), is skipped for 30 s, and the request is tried on another copy for
  up to 10 s. These are passive checks: Caddy runs no active health checks for dynamic
  upstreams. A hung copy costs at most one slow request every 30 s. Once a request
  has reached a copy, Caddy retries only GETs, so a publish is never sent twice; the
  host retries it.
- **WebSockets have no idle timeout** at the edge, and Centrifugo pings every 25 s.
  A config reload keeps open WebSockets for up to 5 minutes instead of closing them
  all at once.
- **Client IP.** Caddy trusts no proxy in front of it: it ignores any
  `X-Forwarded-For` a client sends and sets the header to the address it saw. holler
  (`HOLLER_BEHIND_PROXY=true`) takes the last entry. It logs it only if
  `HOLLER_LOG_CLIENT_IP=true`, and will use it for rate limits (plan step 12).
  Putting a CDN or load balancer in front of Caddy means listing it in Caddy's
  `trusted_proxies` and changing holler to skip it, or holler would see the CDN's
  address.
- `read_header` is limited to 10 s, so slow clients can't hold connections open by
  trickling headers.

The tests in `server/edge` (`just test-edge`) check all of this against the whole
stack with two copies of holler and Centrifugo.

---

## Scaling

The demo runs on one machine, but it is built to run on several without design
changes.

- **holler keeps no state.** The keys come from the environment and are shared by all
  instances. Logins live in cookies. Any instance can handle any request, so no sticky
  sessions are needed.
- **Centrifugo shares state through Redis.** Any node can serve any viewer, and any
  node's server API can publish for holler. A new viewer gets the latest messages from
  Redis whichever node they reach.
- **WebSockets skip holler.** holler only handles hosts' requests: creating a session,
  then one short request per message (at most about 4 a second while someone talks,
  after merging) and a viewer count every 5 s. Its load grows with live hosts, not
  viewers.
- **The viewer count uses totals, not a list.** holler asks Centrifugo for presence
  stats (the number of connections) instead of the full presence list, so the cost
  doesn't grow with the audience.
- **Deploys don't end sessions.** When a Centrifugo node stops, its viewers reconnect
  to another one on their own and get the latest messages again. Any holler instance
  can publish for any host, so the host's next request just goes to another one.

What grows with use, and how to add capacity:

| Part        | Grows with                          | To add capacity                         |
|-------------|-------------------------------------|-----------------------------------------|
| Centrifugo  | Connections and messages sent out   | More nodes                              |
| Redis       | Messages published, times the number of Centrifugo nodes | A bigger instance, then Centrifugo's Redis sharding |
| holler      | Live hosts and their messages       | More instances                          |
| Pocket ID   | Sign-ins only                       | A managed login provider, when needed   |

Anything added later that keeps state, such as licenses or rate-limit counters, goes
in shared storage (Postgres or Redis), never in an instance's memory.

Ideas for larger scale and lower cost, such as serverless holler and cheaper servers
for Centrifugo, are in [infrastructure.md](infrastructure.md).

---

## Tech stack

| Layer               | Choice                                   | Why |
|---------------------|------------------------------------------|-----|
| Front-end language  | TypeScript                               | Typed message formats across host and viewer |
| Front-end framework | Svelte 5                                 | Small bundles for phones; same as link-server |
| Build tool          | Vite                                     | Fast dev server; standard for Svelte |
| Styling             | Tailwind CSS + daisyUI                   | Same as link-server; quick, consistent UI |
| Icons               | lucide-svelte                            | Same as link-server |
| PWA                 | vite-plugin-pwa                          | Manifest and service worker, so the app can be installed |
| Real-time client    | `centrifuge` (official JS client)        | Viewers only; reconnect and recovery built in |
| QR codes            | `qrcode` (npm)                           | Draws the join link to a canvas or SVG, offline |
| Encryption          | Web Crypto API (built into browsers)     | AES-256-GCM with no extra library |
| Server language     | Go                                       | One static binary; same as our other projects |
| HTTP router         | chi                                      | Same as link-server; works with the standard `net/http` |
| OIDC client         | `github.com/coreos/go-oidc/v3` + `golang.org/x/oauth2` | Standard OIDC login; works with any provider |
| Login cookie        | `github.com/gorilla/securecookie`        | Signs and encrypts the login cookie |
| Real-time server    | Centrifugo `v6.10.5` (open source)       | Self-hosted pub/sub; see data-model.md |
| Centrifugo engine   | Redis `8.12.2-alpine`                    | Lets Centrifugo run as several nodes |
| Edge proxy          | Caddy `2.11.9-alpine`                    | Automatic HTTPS, path routing, load balancing |
| Login provider      | Pocket ID `v3.0.0`                       | Small self-hosted OIDC provider; passkey sign-in |
| Task runner         | just                                     | Same as link-server |
| Containers          | Docker + Docker Compose                  | Runs every part together, locally and deployed |

**Image versions are pinned exactly.** `docker-compose.yml` uses the full version tags
above, never `latest` or a major-only tag like `v6`. The `Dockerfile`'s base images
follow the same rule (an exact tag, or a digest where the image has no version tag),
and so do the actions in CI (a commit hash). `just check-images` enforces it for
images, and CI runs it. Upgrades are deliberate: change the tag, run the full test
suite, then deploy. The versions were current in December
2026.

Browser features the app relies on:

- **WebSocket** (all browsers).
- **Web Crypto** (`crypto.subtle`) for end-to-end encryption. Browsers only offer it on
  HTTPS or `localhost`.
- **Screen Wake Lock**, so the host's screen doesn't sleep mid-session.
- **Web Speech API** (`SpeechRecognition`) for the browser's own speech recognition,
  which asks for the microphone itself. Chrome and Safari only; elsewhere hosts get
  demo text.

The demo uses none of these: WebRTC, STUN or TURN. holler has no database (Pocket ID
keeps its own users in SQLite).

---

## Repository layout

```
Holler/
  README.md
  LICENSE                   AGPL-3.0
  AGENTS.md                 guidance for coding agents (CLAUDE.md imports it)
  .env.example              every variable below, with placeholder values
  justfile
  docker-compose.yml        caddy + holler + centrifugo + redis + pocket-id
  compose.dev.yml           dev only: Centrifugo and Pocket ID ports on localhost
  Dockerfile                builds web/, then the Go binary with web/dist embedded
  scripts/                  dev key generation, image pin check
  docs/
    architecture.md
    data-model.md
    considerations.md
    fast-follow.md
    plan.md
    infrastructure.md
  web/                      Svelte PWA (package.json, vite.config.ts, src/)
  server/                   Go module (main.go, internal/…)
  tools/
    loadtest/               simulated viewers and hosts for load tests
  deploy/
    caddy/Caddyfile
    centrifugo/config.json
```

---

## Development

`just dev` starts five things:

1. **Redis** in Docker.
2. **Centrifugo** in Docker, using Redis, as in production.
3. **Pocket ID** in Docker, on its own port.
4. **The Go server** with `go run`, in dev mode. It stands in for the edge proxy: it
   proxies `/connection/websocket` to Centrifugo and the front end to Vite.
5. **The Vite dev server**, with hot reload.

You open the Go server's address, `http://localhost:8080`, so dev uses the same
single origin as production. `HOLLER_PUBLIC_URL` in `.env` is the full stack's address
(`http://localhost:8088` behind Caddy, from `just up`); `just dev` overrides it, and
`compose.dev.yml` points Centrifugo at the dev address instead.
The containers in dev publish ports on `localhost` only, through `compose.dev.yml`.
`docker-compose.yml` on its own publishes nothing but Caddy's port, so it can be
scaled.

Run `just keys` once first: it writes `.env` with fresh keys and won't overwrite an
existing one.

**Plain HTTP locally.** `just keys` sets the full stack up on plain HTTP: Holler at
`http://localhost:8088` and Pocket ID at `http://auth.localhost:8088`
(`HOLLER_SITE_ADDRESS` and `POCKET_ID_SITE_ADDRESS` start with `http://`).
`*.localhost` names reach your own machine without DNS, and browsers treat
`localhost` and `*.localhost` as secure, so the microphone, Web Crypto and passkeys
work with no certificate. holler accepts plain HTTP for these names only.

Don't use Caddy's local certificates to get HTTPS locally by trusting its root
certificate: anyone with its private key, which sits in the `caddy-data` volume, could
then impersonate any website to that machine. The test stacks (`just e2e`,
`just test-edge`) do use HTTPS, with Caddy's local certificate, and trust it only
inside the tests.

**Pocket ID setup.** Pocket ID runs behind Caddy at `http://auth.localhost:8088`
(`POCKET_ID_URL`). holler reaches the same Pocket ID inside
Docker at `OIDC_INTERNAL_URL` (`http://pocket-id:1411`), while checking tokens against
the public issuer URL.

**Test accounts.** `just up` and `just dev` seed Pocket ID for local testing
(`scripts/seed-pocket-id.sh`). They create two users, `admin` (a Pocket ID admin) and
`user`. They also create a confidential client `holler` that all users may use, with
consent skipped, and write it to `.env` as `OIDC_ISSUER_URL`, `OIDC_CLIENT_ID` and
`OIDC_CLIENT_SECRET`, restarting holler to pick it up. Anything that already exists is
left alone. If `.env` already names a different client, the client step is skipped
and yours is used. Seeding goes through Pocket ID's API with
`POCKET_ID_STATIC_API_KEY`, which `just keys` generates (and `just up` adds to an
older `.env`). It runs only when Pocket ID is on `localhost` or a `*.localhost` name,
and production never sets that key.

The test accounts have no passkeys. `just login admin` (or `user`) prints a one-time
sign-in link that lasts an hour. Open it, choose Sign in, skip or add a passkey, then
use Sign in on Holler.

`just dev` has no Caddy, so there Pocket ID is at `http://localhost:1411` and holler
uses that as the issuer. Both share Pocket ID's data, so the same accounts and client
work in both. Passkeys are tied to the hostname, so each address needs its own
passkey on the same account.

**Passkeys need a secure origin.** On `localhost` that's automatic. Anywhere else,
Pocket ID must be on HTTPS, and passkeys are tied to its hostname, so changing the
hostname later means re-registering them.

**Testing with real phones.** Phones scanning the QR code need to reach your machine,
and browsers require HTTPS for Web Crypto, service workers and (later) the microphone.
Plain `http://<LAN IP>` doesn't work, because viewers can't decrypt the transcript
without Web Crypto. Use one of these:

- **Tailscale Serve or Funnel**, which gives HTTPS with no certificate setup.
  link-server already uses Tailscale.
- **mkcert** for a locally trusted certificate on your LAN.

The QR code is built from the app's own address (`location.origin`), so it works the
same in either setup.

---

## Testing

| What                                   | Tool                          |
|----------------------------------------|-------------------------------|
| Segment store, merging updates, LoremProvider, WebSpeechProvider (with a fake recognizer) | Vitest |
| Encryption: messages round-trip; wrong key, tampered message or other session ID fail | Vitest |
| Svelte and TypeScript types            | `svelte-check`, `tsc`         |
| Go handlers, host secret checks, what holler passes to Centrifugo | `go test` |
| Centrifugo's config: who may connect, subscribe, publish and read presence, recovery, two nodes, nothing readable in Redis | `go test -tags integration` against two Centrifugo nodes and Redis in Docker (`just test-centrifugo`) |
| Transport adapters: the six transport requirements, retries, reconnects, connection state | One contract suite, run by Vitest against the in-memory pair and against two copies of holler and Centrifugo and Redis in Docker (`just test-centrifugo`) |
| Login flow and the auth check on `/api` | `go test` against a fake OIDC provider (`httptest`) |
| End to end: host publishes, viewer sees text, and no plain text reaches Centrifugo | Playwright on a phone screen, against the whole stack with two copies of holler and Centrifugo behind Caddy (`just e2e`) |
| Several servers: the same tests with two holler and two Centrifugo instances, host and viewer on different nodes, and a node restarted mid-session | Playwright, against `docker compose up --scale` |

The transport interfaces make tests easy: an in-memory `HostTransport`/`ViewerTransport`
pair (`web/src/lib/transport/memory/`) lets host and viewer logic be tested without
Centrifugo, and it passes the same contract tests as the real adapters.

This table is the overview. The tests required for each build step, including the
Centrifugo permission tests, resilience tests and load tests, are in
[plan.md](plan.md).

---

## Deployment (demo)

`docker compose up` on any small Linux host runs the whole system: the `caddy`,
`holler`, `centrifugo`, `redis` and `pocket-id` containers. Set `HOLLER_SITE_ADDRESS`
and `POCKET_ID_SITE_ADDRESS` to real hostnames (no `http://`): Caddy then gets them
certificates and serves HTTPS. holler refuses a plain HTTP public URL anywhere but
`localhost`. Caddy provides HTTPS, or
Tailscale Funnel can sit in front of it. Pocket ID's data volume holds its users and
passkeys, so it needs backing up.

To run more copies on one machine: `docker compose up --scale holler=2 --scale
centrifugo=2`. Across several machines, the same containers run behind a load
balancer, with one shared Redis.

Pocket ID needs **its own HTTPS hostname** (for example `auth.<domain>`), next to
Holler's, and Caddy serves it (`POCKET_ID_SITE_ADDRESS`). Hosts' browsers use its
public issuer URL. holler must check tokens against that same URL, but may reach the
provider another way: `OIDC_INTERNAL_URL` sends its requests to Pocket ID's container
directly.

Configuration is through environment variables:

| Variable              | Used by     | Purpose                                         |
|-----------------------|-------------|-------------------------------------------------|
| `HOLLER_PUBLIC_URL`   | holler, Centrifugo | Holler's public origin, such as `https://holler.example.com`: builds the OIDC callback URL and is the only origin Centrifugo accepts. Origin form only: no path or trailing `/`, and no default port, because Centrifugo compares it as a string |
| `HOLLER_ADDR`         | holler      | Listen address (default `:8080`)                |
| `HOLLER_SESSION_KEY`  | holler      | HMAC key for host secrets: at least 32 random bytes, base64url |
| `HOLLER_COOKIE_KEYS`  | holler      | Login cookie keys: 64 random bytes each (32 to sign, 32 to encrypt), base64url, comma-separated, newest first |
| `OIDC_ISSUER_URL`     | holler      | The provider's issuer URL (Pocket ID's public address) |
| `OIDC_CLIENT_ID`      | holler      | Holler's client ID at the provider              |
| `OIDC_CLIENT_SECRET`  | holler      | Holler's client secret at the provider          |
| `OIDC_INTERNAL_URL`   | holler      | Optional: where holler reaches the provider when the issuer URL only works from outside Docker, such as `http://pocket-id:1411`. Only the connection changes; tokens are still checked against `OIDC_ISSUER_URL` |
| `HOLLER_CENTRIFUGO_API_KEY` | holler, Centrifugo | Key for Centrifugo's server API: at least 32 characters (`just keys` makes 32 random bytes, base64url) |
| `HOLLER_CENTRIFUGO_API_URL` | holler | Centrifugo's server API, on its internal port: `http://centrifugo:9000` in `docker-compose.yml`, `http://127.0.0.1:9000` in dev |
| `POCKET_ID_URL`       | Pocket ID   | Pocket ID's public address (`http://auth.localhost:8088` locally) |
| `POCKET_ID_SITE_ADDRESS` | Caddy    | The hostname Caddy serves Pocket ID on: `http://auth.localhost` locally, a real hostname (HTTPS) when deployed |
| `POCKET_ID_ENCRYPTION_KEY` | Pocket ID | Encrypts Pocket ID's stored data            |
| `POCKET_ID_STATIC_API_KEY` | Pocket ID | Local testing only: a full admin key for Pocket ID's API, which seeding uses to create test accounts. Never set it in production |
| `HOLLER_SITE_ADDRESS` | Caddy       | The public hostname Caddy serves and gets a certificate for. Starting with `http://` (locally, `http://localhost`) it's served on plain HTTP instead |
| `HOLLER_HTTPS_PORT`   | Caddy       | Host port for HTTPS (default `8443`)            |
| `HOLLER_HTTP_PORT`    | Caddy       | Host port for HTTP (default `8088`)             |
| `HOLLER_DEV`          | holler      | `true` turns on dev mode; `just dev` sets it    |
| `HOLLER_BEHIND_PROXY` | holler      | `true` when only the edge proxy can reach holler: the client IP comes from `X-Forwarded-For`. `docker-compose.yml` sets it |
| `HOLLER_LOG_CLIENT_IP` | holler     | `true` adds the client IP to request logs. Off by default: an IP is personal data |
| `CENTRIFUGO_URL`      | holler      | Dev mode only: where to proxy WebSockets        |
| `HOLLER_DEV_WEB_URL`  | holler      | Dev mode only: the Vite dev server, where to proxy the front end |

Centrifugo's config (`deploy/centrifugo/config.json`) holds its ports, its Redis
address and the channel rules. The API key and the allowed origin come from the
environment (`docker-compose.yml` maps them to Centrifugo's `CENTRIFUGO_*`
variables), because each deployment has its own.

Keys come from the environment or a `.env` file that is not committed. `.env.example`
lists every variable with placeholder values.

---

## Swapping the backend later

To move from Centrifugo to a managed service (Supabase, Ably, …):

1. Write a new adapter pair in `web/src/lib/transport/<name>/`. Messages stay
   encrypted, so the new service never sees transcript text either.
2. Check it against the six requirements in data-model section 5.
3. If the new service handles publish permissions itself (Supabase and Ably do), the
   host can publish to it directly: holler's publish and viewer-count endpoints can
   go, along with Centrifugo, Redis and the WebSocket route in Caddy. The Go server still serves the app, handles host sign-in and creates
   sessions.

Nothing in the web app outside `transport/` changes.

## Swapping the login provider later

To move from Pocket ID to Google, Auth0, Okta or any other OIDC provider, register
Holler as a client there and change the three `OIDC_*` variables. No code changes.
(GitHub is the exception: its standard login isn't full OIDC, so it would need a
small special case, or go through a provider like Dex.)

**But this also changes who can host.** In v1, anyone the provider lets sign in can
host, so with Google that would be any Google account. Licensed hosting
([fast-follow.md](fast-follow.md) section 1) has to be in place before moving to a
provider with open sign-up.

---

## Open

- Where the demo is hosted.
- Which managed transcription service to offer next to browser speech recognition,
  and whether it runs in the browser or needs a server-side proxy to keep its API key
  secret. If it needs a
  proxy, that becomes a new endpoint in the Go server. See
  [fast-follow.md](fast-follow.md) section 2.
