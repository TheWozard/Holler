# V1 plan

The steps to build the v1 demo, and the tests that show each step works. The design is
in [architecture.md](architecture.md) and [data-model.md](data-model.md).

---

## Goal

A working demo of the core idea: a signed-in host starts a session, viewers scan a QR
code and read the transcript live on their phones. Transcription is the browser's own
speech recognition, or the `LoremProvider` stub for demos and tests.

The **front end is as simple as it can be**. Most of the work goes into a backend that
is:

- **Secure:** only the host can publish, servers can't read transcripts, and every
  security rule in the docs has a test that tries to break it.
- **Stable:** reconnects, restarts and deploys don't end sessions or lose messages
  that viewers were meant to get.
- **Scalable:** runs as several copies of holler and Centrifugo from the start, and is
  load-tested before the demo.

## Rules for every step

- **A step is done when its tests pass in CI**, not when the code works by hand.
- **Security rules get negative tests.** Each "only X can do Y" has a test where
  someone else tries and is refused.
- **Integration tests use real services.** Centrifugo, Redis and Caddy run in Docker
  Compose. Mocks are only for unit tests.
- **Everything runs with two copies** of holler and Centrifugo in the end-to-end tests,
  so nothing can quietly depend on a single server.

---

## The front end, kept minimal

Two pages, stock daisyUI components, no custom design.

**Host (`/`)**
- Signed out: a "Sign in" button.
- Signed in: a title field (optional) and a "Start" button.
- Live: the QR code, the join link with a copy button, connection state, viewer count,
  the transcript as it's sent, and an "End" button.

**Viewer (`/j/<id>#<key>`)**
- The session title and status, the transcript, and connection state.
- Messages for: link has no key or the wrong key, session ended, and "please reload"
  for a newer protocol version.

Not in v1: settings, history, themes, animations, an install prompt beyond what
vite-plugin-pwa gives by default.

---

## Decided before starting

These are recorded in the docs, and the steps below build them:

| Decision | Choice | Where |
|---|---|---|
| How only the host publishes | The host sends messages to holler, which checks its login and host secret and publishes through Centrifugo's server API. No Centrifugo client may publish. (Changed in step 6: the original per-client token permissions are Centrifugo PRO only.) | data-model section 6 |
| Session ID | 128 bits from `crypto/rand`, 22 base64url characters | data-model sections 1 and 6 |
| Host secret input | Session ID and user ID, each preceded by its length | data-model section 6 |
| Centrifugo engine | Redis | architecture.md, "Scaling" |
| Image versions | Exact tags: Centrifugo `v6.10.5`, Redis `8.12.2-alpine`, Caddy `2.11.9-alpine`, Pocket ID `v3.0.0` | architecture.md, "Tech stack" |

---

## Steps

### 1. Repo skeleton and CI

- `justfile`, `docker-compose.yml`, Go module in `server/`, Svelte app in `web/`.
- CI runs on every push: Go tests and `go vet`, `govulncheck`, Vitest,
  `svelte-check`, `npm audit`, and a secrets scan.
- Compose starts Caddy, holler, Centrifugo, Redis and Pocket ID, all with health
  checks, each image pinned to the exact version above.
- Generate the dev keys with a `just` task; they go in `.env`, which isn't committed.

**Tests**
- CI passes on the empty project.
- CI fails if any image in `docker-compose.yml` uses `latest` or a tag without a full
  version.
- `docker compose up` brings every container to healthy.

### 2. Protocol, encryption and segment store (`web/src/lib/`)

- Types: `Session`, `Segment`, `HostMessage`, `WireMessage`.
- `crypto/`: generate a key, encrypt (seal) and decrypt (open) messages with
  AES-256-GCM and the AAD `holler:1:<sessionId>`.
- `transcript/`: the segment store, `rev` handling, and merging to one publish per
  250 ms.
- `provider/lorem/`: `LoremProvider`, with timings as settings.

**Tests** (Vitest)
- Encryption: a message round-trips. Each of these fails to decrypt: wrong key, one
  changed byte, a different session ID, and a missing or malformed field.
- A new IV for every message (no repeats over 100,000 messages).
- Key encoding: 32 bytes ↔ 43 base64url characters, and bad lengths are rejected.
- Segment store: lower `rev` is dropped, final segments never change, at most one
  non-final segment, and render order follows `id`.
- Merging: many interim updates in 250 ms produce one publish, and a final result is
  published immediately.
- Unknown `type` and unknown fields are ignored, and a higher `v` is reported.

### 3. holler server basics

- Config loaded from the environment at startup. holler refuses to start if a key is
  missing or too short.
- `GET /healthz`. Serves the built app, with `index.html` for `/j/*`.
- Security headers on every response: CSP, HSTS, `Referrer-Policy: no-referrer`,
  `X-Content-Type-Options: nosniff`, `frame-ancestors 'none'`.
- Request body size limits. Structured logs that never include cookies, tokens or
  request bodies.

**Tests** (`go test`)
- Startup fails for each missing or weak key.
- Every route returns the security headers.
- Oversized bodies are refused.
- Log output from a full request contains no cookie or token values.

### 4. Host sign-in (OIDC)

- `/auth/login`, `/auth/callback`, `/auth/logout`, `/api/me`.
- `state`, `nonce` and PKCE verifier in a short-lived signed cookie.
- User ID is `iss` + `sub`.
- Login cookie: `__Host-` name prefix, `HttpOnly`, `Secure`, `SameSite=Lax`, 12 hours,
  with key rotation supported.
- `POST` endpoints check the `Origin` header.

**Tests** (`go test` against a fake OIDC provider)
- The happy path sets the cookie, and `/api/me` returns the user.
- Each is refused: wrong `state`, wrong `nonce`, a reused code, an ID token from
  another issuer or audience, an expired ID token.
- A tampered, expired, or unknown-key cookie gets `401`.
- A cookie made with the old key still works after rotation, until that key is
  removed.
- A cross-origin `POST` is refused.
- A login started on one holler instance finishes on another.

### 5. Sessions

- `POST /api/sessions`, as in data-model section 6.
- Step 6 replaced the Centrifugo connection tokens first built here with
  `POST /api/sessions/{id}/messages` and `POST /api/sessions/{id}/viewers`.

**Tests** (`go test`)
- Every endpoint returns `401` without a login cookie.
- The session ID has the agreed length and alphabet.
- Publishing and the viewer count are refused for: another user's host secret, a
  changed secret, a secret for another session ID, and a signed-out user, and nothing
  reaches Centrifugo.
- Host secrets can't be confused by moving characters between the session ID and the
  user ID.

### 6. Centrifugo and Redis

- `deploy/centrifugo/config.json`: Redis engine, the `meta` and `seg` namespaces
  (history size 1, 2 h TTL, presence on `seg`), anonymous connect and subscribe, no
  client publishing, presence or history, no tokens accepted, `allowed_origins`, a
  channel limit per connection, a message size limit, and the server API on an
  internal port with a key.
- holler publishes for the host: `POST /api/sessions/{id}/messages` and
  `POST /api/sessions/{id}/viewers` (data-model section 6), through a small client
  for Centrifugo's server API.

**Tests** (`go test`)
- Only the host publishes or reads the viewer count; everyone else is refused and
  nothing reaches Centrifugo.
- Messages with a bad shape (version, IV, ciphertext encoding or size, extra fields)
  are refused; holler passes on exactly `{v, iv, ct}`.
- The API client sends the key, never follows redirects, and never puts the key in an
  error.

**Tests** (`go test -tags integration` against two Centrifugo nodes and Redis in
Compose: `just test-centrifugo`)
- Refused:
  - any client publishing, even one subscribed to the channel
  - a viewer asking for presence, presence stats or history
  - any token, including unsigned (`alg: none`) and HMAC-signed ones
  - a connection from another origin
  - a connection subscribing to more than 2 channels, or to a channel outside
    `meta:` and `seg:`
  - the server API with a wrong or missing key, or on the public port
- Allowed: holler publishing to both channels, and reading presence stats, which
  count exactly the viewers and drop when one leaves.
- A new subscriber that asks to recover receives the last message on each channel
  first, then live messages, in order.
- With two Centrifugo nodes: a message published through node A reaches a viewer on
  node B, and a viewer joining on node B gets the last message.
- Redis holds only ciphertext: scan its keys after a session and find no plain text.

### 7. Edge proxy (Caddy)

- `deploy/caddy/Caddyfile`: HTTPS, `/connection/websocket` to Centrifugo and the rest
  to holler, load balancing across copies, health checks, client IP passed on, idle
  timeouts longer than Centrifugo's ping interval.

**Tests** (`go test -tags edge` against the whole stack with two copies of holler and
Centrifugo: `just test-edge`)
- Each path reaches the right service, Centrifugo's other endpoints and server API
  aren't reachable, and only Caddy publishes a port.
- A WebSocket stays open for 10 minutes with no messages (`EDGE_LONG=1`).
- After `--scale holler=2 --scale centrifugo=2`, requests reach every copy.
- A stopped copy gets no traffic: every request still succeeds.
- A hung copy (running, but not answering) costs at most one slow request, then gets
  no traffic. Caddy runs no active health checks for upstreams found in DNS, so its
  passive checks do this.
- holler sees the client's real IP, not one the client sends and not Caddy's.
  Centrifugo doesn't use the client IP for anything, so it isn't checked there.

### 8. Transport adapters

- `transport/centrifugo/`: the host adapter posts to holler (create, publish, and the
  viewer count polled every 5 s); the viewer adapter subscribes to Centrifugo
  anonymously. `transport/memory/` is an in-memory pair for tests.
- `transport/queue.ts`, shared by host adapters: one message at a time, in order,
  each retried with backoff until it succeeds or is refused.
- `crypto/secure-transport.ts`: `SecureHost` seals before `publish`, and
  `SecureViewer` opens after `onMessage`, each one message at a time so Web Crypto
  can't reorder them. The key stays in `crypto/`.

**Tests**
- One contract test suite (`transport/contract.ts`) for the six requirements in
  data-model section 5, plus close and leave. It runs against the in-memory pair
  (Vitest) and against the Centrifugo adapters with two copies of holler and
  Centrifugo and Redis in Compose (`just test-centrifugo`), where the host is signed
  in with a login cookie made by `server/integration/mintlogin`.
- Against Compose: holler refuses a host that isn't signed in, and one publishing to
  a session it didn't create, and the viewer gets nothing from it.
- The viewer adapter asks to recover on its first subscribe (offset 0, no epoch), so
  it gets the last message on each channel; on a reconnect it recovers from its own
  position. Checked with a fake Centrifugo, and against real Centrifugo by the
  contract.
- A failed publish is retried in order, and `ConnectionState` reports it. A refused
  message is dropped and the next goes; a refused host (401, 403) stops everything.
- `ConnectionState` goes through `reconnecting` and back to `connected` when the
  connection drops: the tests cut a transport's requests and WebSockets.
- Sealing and opening keep the host's order even when Web Crypto finishes out of
  order, and the host secret never appears in an error.

### 9. Minimal UI

- The two pages described above: `web/src/lib/ui/`, over `HostSession` and
  `ViewerSession` (`web/src/lib/host/`, `web/src/lib/viewer/`), which have Vitest
  tests against the in-memory transports.
- Building and reading join links lives in `web/src/lib/crypto/join-link.ts`, since
  the fragment is the key. The QR code is a PNG data URL (`qrcode`), which the CSP
  allows.
- The host sends the session message again every 30 minutes, because Centrifugo
  keeps the last message for 2 hours.

**Tests** (Playwright, mobile viewport, against Compose with two copies of each
service behind Caddy: `just e2e`)
- The e2e stack has no sign-in provider: the test checks that "Sign in" leads to
  `/auth/login`, then signs the host in with a cookie from
  `server/integration/mintlogin`. The OIDC flow is tested by `go test` against a fake
  provider (step 4); signing in through Pocket ID end to end waits for step 13.
- Sign in, start, open the join link in a second browser, and see the text arrive.
- The viewer shows the title, status changes and the ended state.
- A link without a key, or with a wrong key, shows "This link is incomplete".
- With browser speech recognition (a fake recognizer, since headless browsers have
  no microphone), what the host says reaches the viewer; a blocked microphone shows
  the host a warning, the session stays live, and Try again starts listening again.
- A viewer joining mid-session sees the sentence in progress. The host page runs on
  Playwright's fake clock, so nothing new is published after the viewer joins.
- No plain text in any WebSocket frame or host request, and none in the ciphertext
  once decoded, and the key never leaves the browser.
- The QR code decodes to the exact join link.

### 10. Resilience

**Tests** (Playwright and scripts, two copies of each service)
- Stop the Centrifugo node a viewer is on: the viewer reconnects to the other node and
  keeps receiving.
- Stop a Centrifugo node: holler keeps publishing through the other one.
- Restart every holler instance mid-session: the host's publishes retry and resume.
- Restart Redis: clients reconnect, publishing resumes, and the behavior is written
  down in architecture.md.
- A rolling deploy of all services during a session: the session keeps going.

### 11. Load testing

A small Go tool in `tools/loadtest/` that runs many simulated viewers with the
Centrifugo Go client, and hosts using `LoremProvider` timings sped up.

**Scenarios**
- One session with 5,000 viewers.
- 200 sessions with 25 viewers each.
- 1,000 viewers joining within 10 seconds, as at the start of a talk.

**Measure:** time from publish to delivery (p50 and p95), CPU and memory per service,
Redis load, and the cost of the viewer-count check.

**Done when** results are written down in this file, with any limits found, and
delivery p95 stays under 500 ms in every scenario.

### 12. Security pass

- Walk through each "What it doesn't protect" item in data-model section 4 and each
  security rule in the docs, and check a test covers it.
- Run a scanner such as OWASP ZAP (baseline scan) against the deployed demo.
- Check logs from a full run for keys, tokens, cookies and transcript text.
- Confirm no container port other than Caddy's is reachable from outside.
- Rate-limit signed-in hosts: nothing yet limits how often a host can create sessions
  or publish (`POST /api/sessions`, `/messages`, `/viewers`), so one account can load
  Centrifugo and Redis. The counters go in Redis, not holler's memory, so every
  instance shares them. Test: a host over the limit gets `429` and nothing reaches
  Centrifugo, while other hosts are unaffected.

### 13. Demo deployment

- A host, DNS for Holler and Pocket ID, HTTPS, `.env` with fresh keys, Pocket ID backups.
- Pocket ID at its own hostname through Caddy is already in place locally
  (`https://auth.localhost:8443`, with holler reaching it at `OIDC_INTERNAL_URL`);
  the deployment sets `POCKET_ID_SITE_ADDRESS`, `POCKET_ID_URL` and
  `OIDC_ISSUER_URL` to the real hostname (architecture.md, "Deployment").
- A smoke test after each deploy: sign in, start a session, a viewer sees text.

---

## Definition of done for v1

- Every step's tests pass in CI.
- The end-to-end, resilience and load tests pass with two copies of holler and
  Centrifugo.
- Load test results are recorded here.
- The docs match what was built.
