# Considerations

Options we looked at and didn't choose, kept short so the reasoning isn't lost.
**Rejected** means we don't plan to use it. **Deferred** means not in v1, but it may
come back.

Current choices are in [architecture.md](architecture.md) and
[data-model.md](data-model.md), and the build steps in [plan.md](plan.md). Features
planned for right after the v1 demo are in [fast-follow.md](fast-follow.md).

---

## Transport

### Peer-to-peer WebRTC (host to each viewer) — Rejected
**Pros:** The transcript never touches our servers, and there's no relay to pay for.
**Cons:** Still needs a signaling server and TURN relays, fails on some networks
(especially cellular), and the host's phone must send every update once per viewer.
**Why:** Reliability matters more than keeping messages off our servers. End-to-end
encryption keeps the text private anyway: the relay only sees encrypted messages.

### Viewers relaying to each other — Rejected
**Pros:** Takes load off the host.
**Cons:** Hard to make reliable: when one viewer drops, everyone downstream loses the
feed.
**Why:** A server relay already removes the load from the host.

### Serverless signaling (QR-only, public trackers like Trystero) — Rejected
**Pros:** No server of our own.
**Cons:** A QR code only goes one way, so the viewer's reply can't get back. Public
trackers are run by others and are unreliable.
**Why:** It only mattered for peer-to-peer, which was rejected.

### SFU media server (LiveKit, mediasoup) — Deferred
**Pros:** The standard way to fan out live audio and video; can carry text too.
**Cons:** Far more than text needs.
**Why:** Text doesn't need WebRTC. Worth another look if viewers ever get live audio.

---

## Relay backend

### Supabase Realtime — Deferred
**Pros:** Managed, with presence built in, and its access rules mean host-only
publishing needs no server code.
**Cons:** A vendor dependency; free-tier message and connection limits.
**Why:** The demo is self-hosted. It's the first swap candidate behind the transport
interface.

### Ably — Deferred
**Pros:** Strongest reliability guarantees; built for one-to-many fan-out.
**Cons:** Needs a token endpoint, and billing per delivered message adds up with many
viewers.
**Why:** The demo is self-hosted. A swap candidate if reliability at scale becomes the
priority.

### Pusher, PubNub, Firebase — Rejected
**Pros:** Mature managed services.
**Cons:** Pusher's free tier is too small for even one long talk; PubNub is aimed at
larger companies; Firebase is a synced database rather than pub/sub.
**Why:** Supabase and Ably fit better.

### Custom WebSocket relay — Rejected
**Pros:** About 150 lines, one process, host-only publishing built in.
**Cons:** We'd own reconnects, presence and edge cases that off-the-shelf servers
already handle.
**Why:** We chose Centrifugo, which is mature and well tested.

### Soketi, Mercure (other self-hosted servers) — Rejected
**Pros:** Open source and self-hosted; Soketi works with Pusher's client libraries.
**Cons:** Fewer features than Centrifugo, such as presence and keeping the last
message for new subscribers.
**Why:** Centrifugo covers all six transport requirements.

### NATS as Centrifugo's broker — Deferred
**Pros:** Faster pub/sub between Centrifugo nodes than Redis.
**Cons:** Centrifugo would still need Redis for history and presence, so it's two
systems instead of one.
**Why:** Redis alone covers everything. Worth another look if Redis becomes the
bottleneck.

### Valkey instead of Redis — Deferred
**Pros:** An open-source (BSD) fork of Redis that Centrifugo also supports.
**Cons:** None for our use; it's a drop-in swap.
**Why:** Redis to start. Valkey is a config change if Redis's licensing or a managed
offering makes it the better fit.

## Host publishing

The host publishes through holler's API, which checks the login cookie and host
secret and calls Centrifugo's server API (data-model section 6).

### Host connects to Centrifugo with a per-session token (`caps`) — Rejected
**Pros:** The host's messages skip holler; holler only signs a token every hour.
**Cons:** Centrifugo's per-connection permissions (the `caps` claim) are a Centrifugo
PRO feature. Open-source Centrifugo ignores them, so the host can't publish. Step 6's
tests found this after step 5 had built the tokens.
**Why:** Publishing through holler works on open-source Centrifugo and reuses the host
secret check holler already has. If holler's load from publishing ever matters,
Centrifugo PRO brings this back.

### Centrifugo PRO — Deferred
**Pros:** `caps` works, so the host publishes straight to Centrifugo, as first
designed.
**Cons:** A paid license for a demo.
**Why:** Not needed: publishing through holler costs one short request per message.

### Namespace options (`allow_publish_for_client`, `allow_presence_for_subscriber`) — Rejected
**Pros:** No holler code on the publish path.
**Cons:** They apply to every client in the namespace: any signed-in host could
publish to every session, or every viewer could read presence.
**Why:** Breaks "only the host publishes".

### Centrifugo publish proxy — Rejected
**Pros:** The host stays on a WebSocket; Centrifugo asks holler to approve each
publish.
**Cons:** Still an HTTP call to holler per message, and holler would need to know who
owns each session (stored state, or ownership encoded in the session ID). Presence
stats still have no host-only permission, so the viewer count would need holler
anyway.
**Why:** More moving parts than publishing through holler, for the same calls.

---

## Scaling

v1 is built to run as several copies of holler and Centrifugo (architecture.md,
"Scaling").

### One Centrifugo node with in-memory storage — Rejected
**Pros:** One fewer container; the simplest setup.
**Cons:** History and presence live in one process, so there can only ever be one
node, and a restart loses the latest messages. Moving to Redis later would change how
the system behaves and is deployed.
**Why:** Redis is one small container. Using it from the start means the demo already
behaves the way a larger deployment does.

### WebSockets proxied through holler in production — Rejected
**Pros:** The Go server controls every connection; no separate edge proxy.
**Cons:** Every viewer holds two connections (to holler, and holler to Centrifugo),
and holler's load grows with the audience.
**Why:** Caddy routes by path and keeps one origin, so holler only proxies in dev.

### Floating image tags (`latest`, `v6`) — Rejected
**Pros:** Security fixes arrive without anyone changing the compose file.
**Cons:** A restart can silently pull a new version, so two servers can run different
versions, and a bad release breaks things nobody changed.
**Why:** Exact tags, upgraded on purpose and tested first.

### Sticky sessions — Rejected
**Pros:** Lets a server keep state in memory for a client.
**Cons:** A client still loses that state when its server goes down, and load spreads
unevenly.
**Why:** Nothing keeps state in memory, so any server can handle any request.

### Traefik as the edge proxy — Deferred
**Pros:** Finds new containers from their Docker labels, so `--scale` needs no config
change. Rate limiting, retries and circuit breakers are built in. A standard ingress
controller on Kubernetes, with a dashboard.
**Cons:** More config: a static file plus labels or Kubernetes resources. HTTPS needs a
certificate resolver set up. The free version can't share Let's Encrypt certificates
across several Traefik copies.
**Why:** Caddy is simpler for a Docker Compose demo: one short Caddyfile and HTTPS with
no setup, and several Caddy copies can share certificates. Traefik is the first choice
if we move to Kubernetes. Switching only means replacing the proxy's config.

### Managed cloud load balancer (AWS ALB, Google Cloud, Azure, Cloudflare) — Deferred
**Pros:** Scales itself and isn't a single point of failure. Nothing to run.
**Cons:** Ties the deployment to one cloud, and costs money from the first request.
**Why:** The demo is self-hosted. It replaces Caddy when Holler runs on a cloud
provider, as long as it routes by path and supports long-lived WebSockets.

### Plain TCP (layer 4) load balancer — Rejected
**Pros:** Simple and fast; doesn't need to understand HTTP.
**Cons:** Can't route by path, so Centrifugo would need its own hostname. That loses
the single origin, and adds a second hostname and certificate.
**Why:** An HTTP-aware (layer 7) proxy keeps everything on one origin.

---

## Data model

### Full transcript for late joiners — Deferred (fast follow 5)
**Pros:** Someone who joins at minute 40 can read what they missed.
**Cons:** Needs history storage, catch-up messages and reconnect logic.
**Why:** v1 shows text from the moment a viewer joins, plus the sentence in progress.

### Join secret / access control — Deferred (fast follow 7)
**Pros:** Stops someone who has the link, such as from a photo of the QR code, from
reading. (The session ID alone already isn't enough, because the key is in the link.)
**Cons:** Adds friction to "scan and read".
**Why:** Open links for v1. Can be added without changing the messages.

### Translation — Deferred (fast follow 9)
**Pros:** Viewers could read in their own language.
**Cons:** Extra provider cost and complexity.
**Why:** Not needed for v1. It can be added later as a new optional field.

### Binary messages (e.g. Protobuf) — Rejected
**Pros:** Smaller and faster to parse.
**Cons:** Harder to debug, and needs a schema toolchain.
**Why:** Messages are small text; JSON is enough.

### Saving sessions to disk — Deferred (fast follow 6)
**Pros:** The host could reload the page without ending the session.
**Cons:** Storage, recovery logic and privacy questions.
**Why:** Not needed for a demo; a reload ends the session. Letting the host resume
after a reload is a fast follow.

---

## Encryption

v1 encrypts every message end to end with a per-session key carried in the join link
(data-model section 4).

### No encryption (trust the relay) — Rejected
**Pros:** Simpler; nothing to get wrong with keys.
**Cons:** Transcripts can be private. Anyone with access to the relay, its logs or a
managed backend could read them, and so could anyone who guesses a session ID.
**Why:** Encryption costs little with Web Crypto, and it lets us move to a managed
backend without handing transcripts to another company.

### Key in the path or query string — Rejected
**Pros:** Survives more copy-and-paste and link-preview tools.
**Cons:** Sent to the server on every request, so it ends up in logs.
**Why:** Browsers never send the part after `#`, so the key stays on devices.

### Passphrase typed by viewers — Rejected
**Pros:** A photo of the QR code alone isn't enough to read.
**Cons:** Adds a step to "scan and read", and short passphrases are easy to guess
offline.
**Why:** Scanning and reading is the point. Stricter access is covered by viewer access
control (fast follow 7).

### A key per viewer, or changing keys during a session — Deferred
**Pros:** The host could remove a viewer by moving everyone else to a new key.
**Cons:** Viewers would have to talk back to the host, and keys need managing.
**Why:** One key per session is enough for v1. May come back with viewer access
control (fast follow 7).

---

## Host sign-in

### Anonymous hosts — Rejected
**Pros:** Nothing to set up; anyone can start a session.
**Cons:** Anyone could run sessions on our servers, with no way to tell who.
**Why:** Hosts use our relay and, later, a paid transcription provider, so they must
sign in. After the demo, hosting also needs a customer license (fast follow 1).

### Provider-specific SDKs (Auth0, Clerk, Firebase Auth, …) — Rejected
**Pros:** Quick setup and ready-made login screens.
**Cons:** Ties the code to one vendor.
**Why:** Standard OIDC lets any provider plug in through configuration.

### Login tokens held in the browser — Rejected
**Pros:** No login handling on the server.
**Cons:** Tokens are readable by JavaScript, so any script injected into the page
could steal them, and refreshing them is fiddly.
**Why:** We're on one origin with a Go server already, so the server does the login
and the browser only holds an `HttpOnly` cookie.

### Dex — Deferred
**Pros:** Lightweight Go provider; passes sign-in through to GitHub, Google or LDAP.
**Cons:** Stores no users itself, so it needs an upstream account provider or fixed
test users.
**Why:** Pocket ID is simpler for a demo. Dex is the fallback if we want GitHub or
Google sign-in.

### Authentik, Zitadel, Keycloak — Deferred
**Pros:** Full-featured self-hosted providers, with admin UIs, user management and
single sign-on for companies.
**Cons:** Need Postgres (and Redis for Authentik), or a heavy Java runtime for
Keycloak.
**Why:** Far more than a demo needs. Any of them can replace Pocket ID later through
configuration.

### Managed providers (Auth0, Okta, Clerk, WorkOS, Cognito, Google) — Deferred
**Pros:** Nothing to host; meets company login requirements.
**Cons:** Vendor dependency and per-user pricing.
**Why:** The demo is self-hosted. They plug in through the same OIDC settings.

### Tailscale identity — Rejected
**Pros:** Free, and already used in link-server: the server learns who is connecting
from the tailnet.
**Cons:** Only works for people on our tailnet.
**Why:** Hosts shouldn't need to join a private network.

---

## License

Holler is open source under `AGPL-3.0-only`. The hosted service is the business.

### Apache-2.0 or MIT — Rejected
**Pros:** The widest adoption; companies use permissive code without a legal review.
**Cons:** Anyone could run a competing hosted Holler from our code and keep their
changes closed.
**Why:** AGPL-3.0 keeps the code open while requiring anyone who hosts a changed
version to share it.

### Source-available (FSL, BSL) — Rejected
**Pros:** Blocks competing commercial hosting outright, then turns into a permissive
license after a few years.
**Cons:** Not open source by the OSI definition, and many contributors and companies
avoid it.
**Why:** We want Holler to be genuinely open source.

### `AGPL-3.0-or-later` — Rejected
**Pros:** The FSF's recommended form; lets the code move to future AGPL versions.
**Cons:** Lets the FSF, not us, decide the terms of future versions.
**Why:** `-only` keeps that choice with the project.

---

## Stack

### TypeScript (Node) server — Rejected
**Pros:** One language, so message types could be shared between client and server.
**Cons:** Separate runtime to deploy.
**Why:** Go gives one static binary and matches our other projects. The server never
touches transcript messages, so nothing is written twice.

### Managed transcription service in v1 — Deferred (fast follow 2)
**Pros:** Accurate speech to text in every browser, from the start.
**Cons:** Picking a service, managing API keys and paying for audio minutes would slow
down the rest of the build.
**Why:** Browser speech recognition gives real speech for free in Chrome and Safari,
with nothing on the server, and `LoremProvider` covers demos and tests. A managed
service is a separate step.
