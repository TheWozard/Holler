# Infrastructure ideas

Ideas for running Holler at larger scale and lower cost, saved for later. **None of
this is part of v1** and none of it is decided. v1 runs as described in
[architecture.md](architecture.md).

---

## What keeps these options open

The v1 design already allows every idea below without code changes, as long as these
rules hold:

- **holler keeps no state in memory.** Logins live in cookies; anything stateful goes
  in shared storage.
- **holler isn't on the WebSocket path.** The edge routes connections straight to
  Centrifugo.
- **Backend-specific code stays behind the transport interfaces.**
- **Messages are end-to-end encrypted,** so any host or service we move to sees only
  ciphertext.

Breaking one of these closes doors. AGENTS.md treats them as ground rules.

---

## The cost picture

Once a real transcription provider is in, it will likely cost more than all the
hosting combined: streaming speech-to-text typically runs tens of cents per audio
hour. Hosting costs matter most for large audiences, and between events, when
everything should idle close to zero.

The two tiers behave differently:

| Tier | Load comes from | Shape | Fits |
|---|---|---|---|
| holler (sign-in, sessions, publishing for hosts) | Live hosts only: one short request per message (up to about 4 a second while someone talks) and a viewer count every 5 s | Short requests, often idle | Serverless |
| Centrifugo + Redis (connections) | Every viewer, for the whole session | Long-lived WebSockets, bursty | A pool of servers that grows and shrinks |

---

## holler as serverless

**What:** Run holler as a serverless service that scales to zero:

- **Google Cloud Run:** runs the same container, no code changes.
- **AWS Lambda with the Lambda Web Adapter:** runs the unchanged Go binary.
- **Fly.io Machines that stop when idle:** similar.

**Why:** holler's load is small and spiky, and grows with hosts, not viewers. Paying per
request costs almost nothing when idle. Go starts quickly (roughly 100–300 ms cold),
which is fine for host requests. A one-hour talk is roughly 15,000 publish requests,
which is still cheap per request; if it ever isn't, Centrifugo PRO lets the host
publish to Centrifugo directly (see [considerations.md](considerations.md), "Host
publishing").

**What it needs:**
- The app's static files move to a CDN (see below), so the serverless function only
  handles `/auth` and `/api`.
- Keys come from the platform's secret store instead of `.env`.
- Postgres for licenses ([fast-follow.md](fast-follow.md) section 1) needs a
  connection pooler (RDS Proxy, or Neon or Supabase's pooler), because many
  short-lived functions would otherwise run out of database connections.
- Rate-limit counters in Redis (fast follow 3) mean the function must reach Redis,
  inside the same private network or through a managed Redis.

## Static app on a CDN

**What:** Serve the built PWA from object storage behind a CDN (S3 + CloudFront, or
Cloudflare).

**Why:** Cheaper and faster than serving files from holler, and it lets holler go
serverless.

**What it needs:** the CDN sets the security headers holler sets today (CSP, HSTS,
`Referrer-Policy: no-referrer` and the rest) and serves `index.html` for `/j/*`. The
CDN becomes part of "code served to viewers", so it must be as trusted as holler is
today (data-model section 4).

## Routing at the CDN or a cloud load balancer

**What:** Replace Caddy with a CDN or cloud load balancer that routes by path: static
files from storage, `/auth` and `/api` to serverless holler, `/connection/websocket` to
Centrifugo.

**Why:** Keeps the single origin, with nothing of our own to run at the edge.
CloudFront, Cloudflare and AWS ALB can all route by path and pass WebSockets through.

**What it needs:** idle timeouts longer than Centrifugo's ping interval, and the
client's IP passed on.

---

## Connection tier: cheaper servers

Long-lived WebSockets don't suit serverless functions. The savings come from how the
Centrifugo pool runs.

### Spot or preemptible servers

**What:** Run Centrifugo on spare cloud capacity, which is often 60–90% cheaper but can
be taken back on short notice.

**Why:** The biggest saving. The design already copes: clients reconnect on their own,
and the latest messages are in Redis. Losing a server is the same as the "stop a
Centrifugo node" test in [plan.md](plan.md) step 10.

**What it needs:** drain a server when the provider warns it's going away, and keep at
least one regular server so a wave of reclaims can't take everything down.

### Autoscaling on connection count

**What:** Grow and shrink the pool based on Centrifugo's connection count, which it
reports as a Prometheus metric. Shrink to 1–2 servers when it's quiet.

**Why:** Pay for viewers actually connected.

**What it needs:** scale up *before* known events. New servers take a minute or more,
while a talk can bring 1,000 viewers in 10 seconds.

### ARM servers

**What:** Run Centrifugo on ARM servers (such as AWS Graviton).

**Why:** Cheaper per connection. Centrifugo publishes ARM images.

### Managed or serverless Redis

**What:** ElastiCache or Memorystore, or a serverless Redis.

**Why:** Nothing to run, and high availability (a replica with automatic failover)
built in. That also removes Redis as the one single point of failure in v1.

**What it needs:** check that it supports what Centrifugo needs, Lua scripts and
pub/sub, before choosing.

---

## Replacing the connection tier

### Managed real-time service (Ably, Supabase)

**What:** Swap Centrifugo and Redis for a managed service behind the transport
interface.

**Why:** Fully pay-per-use, and nothing to run. With end-to-end encryption, the
service never sees transcript text.

**What it needs:** a new adapter pair, checked against the six transport requirements
in data-model section 5. Per-message pricing adds up with large audiences, so compare
costs at expected sizes first. See [considerations.md](considerations.md).

### Cloudflare Durable Objects with WebSocket hibernation

**What:** One Durable Object per session holds its viewers' WebSockets. Hibernation
means idle connections cost almost nothing.

**Why:** Possibly the cheapest option for large, mostly idle audiences, and it runs at
Cloudflare's edge, close to viewers.

**What it needs:** our own relay code, which v1 rejected in favor of Centrifugo. It
would have to provide the last message for new viewers, viewer counts and
reconnects.

---

## Several regions

**What:** Separate Centrifugo and Redis pools in several regions, each serving the
sessions that start there.

**Why:** Lower latency for viewers far from one region, and a regional outage only
affects that region's sessions. It works well because everyone in a session is
usually in the same room.

**What it needs:** a way to send a session's viewers to the right region, for example
a region code in the join link, or a lookup by session ID.
