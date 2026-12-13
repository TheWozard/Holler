# Holler data model

This covers the data Holler sends between devices: the session, the transcript, and the
messages that carry them. Client types are TypeScript, because the first client is a
PWA. The server side is Go.

The transcript goes through a server, not peer-to-peer:

```
host ──publish──▶ relay ──subscribe──▶ viewers
```

The host is the only source of truth and the only one who can publish. Viewers only
read. Messages are **encrypted end to end** (section 4): the relay passes them on but
can't read them. The relay is hidden behind a **transport interface** (section 5), so
the backend can be swapped. The demo uses self-hosted Centrifugo (section 6).

---

## 1. Session

```ts
type SessionId = string;   // 128 random bits, base64url, 22 chars (e.g. "q8Zr3vKfT0aW1nYbLx5uHg")

interface Session {
  id: SessionId;
  title?: string;            // optional, shown to viewers ("Tuesday standup")
  language: string;          // BCP 47 tag of the spoken language, e.g. "en-US"
  createdAt: number;         // Unix ms
  status: SessionStatus;
}

type SessionStatus = "live" | "paused" | "ended";
```

### Join link (QR code contents)

```
https://<holler-host>/j/<sessionId>#<key>
```

- `sessionId` comes from holler when the host creates the session.
- `key` is the session's encryption key (section 4). The host's browser generates it,
  and it is never sent to any server.

**How the key reaches viewers without reaching the server.** The part after `#` is the
URL's *fragment*, and browsers never send it in requests. When a viewer scans the QR
code and the browser loads the page, holler receives only `GET /j/<sessionId>`. The
fragment isn't in the request, the `Referer` header or the server's logs. Once the page
has loaded, the viewer app reads the key from `location.hash`.

The link is open: anyone who has the whole link can join and read while the host is
live. Viewers need no account, no password and no approval step. The session ID alone
is not enough to read anything. Access control for viewers is planned for later
([fast-follow.md](fast-follow.md) section 7).

**Hosts sign in** (OIDC, see [architecture.md](architecture.md)) before they can start
a session.

---

## 2. Transcript

The transcript is an ordered list of **segments**. A segment is about one utterance or
sentence, which is how most streaming providers return results.

```ts
type SegmentId = number;     // 0, 1, 2, … assigned by the host, never reused

interface Segment {
  id: SegmentId;
  text: string;
  final: boolean;            // false = still being revised by the provider
  startMs: number;           // offset from session start (audio time)
  endMs: number;
  rev: number;               // starts at 0, +1 on every change to this segment

  // Reserved for later. Viewers must ignore fields they don't know.
  speaker?: string;          // speaker label, e.g. "S1"
}
```

Rules:

- Providers return **interim** results that change as more audio comes in, then a
  **final** result. Holler maps this onto one segment: interim updates replace its
  `text` and bump `rev`; the final update sets `final: true`.
- Once `final` is true, the segment doesn't change.
- At most one segment is non-final at a time: the one currently being spoken.
- Viewers keep a `Map<SegmentId, Segment>` and render it ordered by `id`. If an update
  has a `rev` lower than or equal to the one the viewer already holds, the viewer drops
  it, and it ignores any update to a segment it holds as final.
- When a segment arrives, the viewer treats any earlier segment it holds that is still
  non-final as final. The host has moved on, so that segment's final update was missed
  (for example during a reconnect) and it won't change again.

This keeps viewers simple. They never splice text; they replace whole segments.

### Joining mid-session

A viewer sees the transcript **from the moment they join**. Earlier text is not sent.
The one exception: on joining, the viewer gets the **latest** session message and the
**latest** segment message. So they see the session's title and status at once, and
don't start mid-sentence.

A viewer who disconnects and reconnects is treated as a new viewer. What was said while
they were gone is not sent. Catch-up after reconnect and the full transcript for late
joiners are planned for later ([fast-follow.md](fast-follow.md) sections 4 and 5).

---

## 3. Transcription provider

The host talks to the provider through one interface, so providers can be swapped
without changing anything else. The host picks one when starting a session: the
browser's own speech recognition, or demo text.

```ts
interface TranscriptionProvider {
  start(audio: MediaStream | null, language: string): void;
  stop(): void;
  onResult: (r: ProviderResult) => void;   // set by the host
  onError?: (message: string) => void;     // set by the host: stopped, won't recover by itself
}

interface ProviderResult {
  text: string;              // full text of the current utterance so far
  final: boolean;            // true = utterance finished, the next result starts a new one
  startMs: number;
  endMs: number;
}
```

The host turns each `ProviderResult` into a segment update: a non-final result revises
the open segment (or opens a new one), and a final result closes it.

If the provider reports an error, such as a blocked microphone, the session stays
live: viewers keep what they have, and the host sees the message with a Try again
button that starts the provider again.

**`WebSpeechProvider`.** The browser's speech recognition (the Web Speech API), on
the host's device. It's free and needs nothing from holler, but the browser decides
who hears the audio: Chrome sends it to Google's speech service and Safari to
Apple's. Firefox doesn't support it, so there the host can only pick demo text.

- It runs continuous recognition with interim results in the session's language.
  Interim results become the open utterance, joined if the browser splits them, and
  each final result is emitted once.
- The API gives no audio times, so `startMs` and `endMs` are measured on the host's
  clock from when the provider started.
- Browsers end a recognition run after a silence or a while. The provider closes
  the open utterance as final and starts a new run. If runs keep stopping at once
  without hearing anything (no network, say), it backs off from 250 ms, doubling,
  and reports an error after six in a row.
- A blocked microphone, a missing one, or an unsupported language stops it and is
  reported as an error.
- When stopped, it emits the utterance in progress as final and ignores anything
  the browser sends later.

**Stub: `LoremProvider`.** It ignores the audio and produces lorem ipsum on a fixed
interval, acting like a real provider:

- Every 300 ms it adds one word to the current utterance and emits an interim result.
- After 8–20 words (random), it emits the utterance as final and starts a new one.
- When stopped, it emits the utterance in progress as final, as real providers do.
- It doesn't use the microphone, so the stub works without a microphone permission.

The timings are settings, so the stub can also be used to load-test with fast updates.
A managed transcription service comes after the demo ([fast-follow.md](fast-follow.md)
section 2).

---

## 4. Messages

The host publishes two kinds of message. Each is one JSON object, encrypted before it
leaves the host (see "End-to-end encryption" below):

```ts
interface SessionMessage {
  type: "session";
  session: Session;
  viewerCount: number;
}

interface SegmentMessage {
  type: "segment";
  segment: Segment;          // the full segment, replacing any earlier rev
}

type HostMessage = SessionMessage | SegmentMessage;
```

When the host publishes:

- **`session`:** at start, on every status change (live, paused, ended), when
  the viewer count changes, and every 30 minutes, because Centrifugo keeps the last
  message for only 2 hours. `ended` is the last message of a session.
- **`segment`:** on each segment update. Interim results can come several times per
  second, so the host merges updates to the same segment and publishes at most once
  per 250 ms: an interim update waits up to 250 ms, and later ones replace it. A final
  result is published immediately and replaces any interim update still waiting.

Viewers send nothing. Connection health, reconnects and viewer counting are the
transport's job, not part of the messages.

Viewers ignore unknown `type` values and unknown fields, and drop a message whose
known fields have the wrong type. A viewer that receives a
message with a higher `v` (see `WireMessage` below) than it supports shows "please
reload".

### End-to-end encryption

Every `HostMessage` is encrypted on the host's device and decrypted on each viewer's.
The relay, holler, logs and any backend we move to later only ever see encrypted
messages.

```ts
interface WireMessage {
  v: 1;                      // protocol version, readable without the key
  iv: string;                // base64url, 12 random bytes, new for every message
  ct: string;                // base64url, AES-256-GCM encryption of the HostMessage JSON
}
```

- **Key:** 32 random bytes, generated by the host's browser when the session starts,
  and written into the join link after `#` as base64url (43 characters). One key per
  session. It is kept in memory only.
- **Cipher:** AES-256-GCM through the browser's built-in Web Crypto API. GCM also
  detects tampering: a changed message fails to decrypt.
- **Bound to the session:** the additional authenticated data (AAD: data that isn't
  encrypted but must match for decryption to succeed) is `holler:1:<sessionId>`. A
  message copied from another session fails to decrypt.
- **Failures:** a viewer drops any message that fails to decrypt. If nothing decrypts,
  or the link has no key, it shows "This link is incomplete. Scan the QR code again."

What it protects: the transcript, title, status and viewer count, from our servers,
from a managed backend, and from anyone who has only the session ID.

What it doesn't protect:

- **Anyone with the whole link can read.** A photo of the QR code is enough, the same
  as without encryption.
- **Metadata stays visible** to the relay: the session ID, when messages are sent and
  how big they are, connection addresses, and the number of viewers.
- **The transcription provider** hears the audio and returns the text, so it sees the
  transcript. With browser speech recognition, that's the browser's speech service
  (Google's in Chrome, Apple's in Safari). Encryption covers what happens after the host's device.
- **Code served by holler.** Whoever runs holler could serve a changed app that leaks
  the key. That's the limit of encryption in any web app: it protects against the relay,
  the backend and logs, not against the operator of the server the app comes from.
- **Replays.** The relay could resend an old message. Viewers already drop segments
  with an older `rev`, so the worst case is briefly showing an old status.

The app must never send `location.href` anywhere, for example in error reports or
analytics. holler sets `Referrer-Policy: no-referrer` as a backstop. Web Crypto only
works on HTTPS or `localhost`.

---

## 5. Transport interface

All backend-specific code lives behind these two interfaces. The rest of the app (the
provider, segment handling, the UI) uses only them. Swapping to Supabase, Ably or
another backend means writing one new pair of adapters.

Transports carry `WireMessage`s, already encrypted. Encryption happens in shared code
before `publish` and after `onMessage` (`SecureHost` and `SecureViewer` in
`web/src/lib/crypto/`), so no adapter handles keys or plain text. Sealing and opening
are asynchronous, so each side runs them one at a time to keep the host's order.

```ts
interface HostTransport {
  /** Creates the session on the backend, with this host as its only publisher. */
  createSession(): Promise<SessionId>;
  /** Queues a message; resolves once the backend has it. */
  publish(kind: "session" | "segment", msg: WireMessage): Promise<void>;
  /** Called when the number of connected viewers changes. */
  onViewerCount: (count: number) => void;
  onConnectionState: (state: ConnectionState) => void;
  /** Publishes nothing; the caller sends the final "ended" session message first. */
  close(): Promise<void>;
}

interface ViewerTransport {
  /** Subscribes anonymously. The latest session and segment messages arrive first. */
  join(sessionId: SessionId): Promise<void>;
  /** A WireMessage as delivered: untrusted, checked when it is opened. */
  onMessage: (msg: unknown) => void;
  onConnectionState: (state: ConnectionState) => void;
  leave(): Promise<void>;
}

type ConnectionState = "connecting" | "connected" | "reconnecting" | "disconnected";
```

- **`createSession` takes no title or language.** The host builds the `Session` on its
  own device and sends it encrypted, so the transport never sees either.
- **`publish` names the message's kind,** which the relay can see anyway (each kind
  has its own channel), so the backend can keep the latest of each.
- **Failures are `TransportError`s,** with a kind: `refused` (this message was
  refused; later ones still go), `fatal` (the host was refused, for example signed
  out; the transport stops), or `closed`. Temporary failures are retried inside the
  transport and only show as `reconnecting`.
- A retry after a lost reply can deliver a message twice. That is harmless: viewers
  drop a segment whose `rev` they already hold, and a repeated session message
  changes nothing.

### What any backend must provide

1. **Only the host can publish** to its session. Anyone else is refused.
2. **Anyone with the session ID can subscribe**, without an account.
3. **A new subscriber gets the latest `session` and latest `segment` message** first,
   then live messages.
4. **The host can learn the viewer count.**
5. **Automatic reconnect** for viewers, and retried publishes for the host, both
   reported as `ConnectionState`.
6. **Messages arrive in the order the host published them,** within each kind. The two
   kinds are independent: a viewer never needs a `session` message ordered against a
   `segment` message.

One contract test suite (`web/src/lib/transport/contract.ts`) checks these against
every adapter pair: the in-memory pair and the Centrifugo adapters, against real
services. See [plan.md](plan.md) step 8.

The backend never needs to read a message, so any backend that carries JSON works.

---

## 6. Demo backend: Centrifugo

All self-hosted. holler and Centrifugo can run as several copies; Redis runs as one:

```
  host ──HTTPS──────────────▶ ┌────────────┐ ── /, /auth, /api ──────▶ holler × N
                              │ edge proxy │     Go: serves the app, creates sessions,
  viewers ──WebSocket───────▶ │  (Caddy)   │     publishes the host's messages
  (anonymous)                 └────────────┘ ── /connection/websocket ▶ Centrifugo × N
                                                                          ▲    │
                                  holler ── server API (internal port) ───┘    │
                                                                             Redis: shared by all
                                                                             Centrifugo nodes
```

The host never connects to Centrifugo. It sends each encrypted message to holler,
which checks that it comes from the session's host and passes it to Centrifugo's
server API. Viewers connect to Centrifugo directly: the edge proxy routes
`/connection/websocket` straight to it, so everything is on one origin and holler
isn't on any viewer's path. See [architecture.md](architecture.md).

**Why the host goes through holler.** Open-source Centrifugo can't give one client the
right to publish to one channel: its per-connection permissions (the `caps` token
claim) are Centrifugo PRO only, and its namespace options would let every client
publish or read presence. So no client gets those rights at all, and holler, which
can already tell the host from anyone else, publishes for it. See
[considerations.md](considerations.md).

### Channels

Each session uses two Centrifugo channels, in two namespaces:

| Channel           | Carries             | Settings                                     |
|-------------------|---------------------|----------------------------------------------|
| `meta:<sessionId>` | `session` messages (encrypted) | history size 1, cache recovery, TTL 2 h |
| `seg:<sessionId>`  | `segment` messages (encrypted) | history size 1, cache recovery, presence on, TTL 2 h |

- **History size 1 with cache recovery** is how requirement 3 is met: a viewer
  subscribing for the first time asks to recover from the start of the stream (offset
  0, no epoch), and Centrifugo answers with the last message on the channel. A plain
  first subscribe gets only the stream position, so the viewer's client must ask:
  the viewer adapter gives the Centrifugo client the position `{ offset: 0, epoch: "" }`.
  On a reconnect the client recovers from its own position, which again gives the
  last message if the viewer missed any.
  History lives in Redis, so every node has it.
- **Presence** on `seg:` lets holler count connections for the host. It asks for
  presence *stats* (just the number of connections), not the full list, so the check
  costs the same with 10 viewers or 10,000. The host isn't connected, so every
  connection is a viewer. The host asks every 5 s and publishes a `session` message
  when the count changes.
- Anonymous clients may connect and subscribe in both namespaces. No client may
  publish, read presence or presence stats, or read history. Centrifugo has no token
  key, so a client that sends a token is refused.
- The server API listens only on Centrifugo's internal port (9000), which the edge
  proxy never routes to, and needs a key that only holler and Centrifugo hold. The
  public port (8000) serves only WebSockets.
- Centrifugo only accepts connections from Holler's origin (`allowed_origins`), limits
  each connection to 2 channels, and refuses client messages over 16 KiB.
- The full config is `deploy/centrifugo/config.json`. The tests in
  `server/integration` (`just test-centrifugo`) check each rule against two real
  Centrifugo nodes and Redis.

### holler server (Go)

A small HTTP service. It holds no state: everything it needs is derived from a
server-side key or carried in the host's signed login cookie.

Every endpoint requires a signed-in host (see architecture.md for the login flow).
Without a valid login cookie they return `401`. Bodies are JSON
(`Content-Type: application/json`).

```
POST /api/sessions
  body:    none
  returns: 201 { sessionId, hostSecret }

POST /api/sessions/{id}/messages
  body:    { hostSecret, channel: "meta" | "seg", message: WireMessage }
  returns: 204 once Centrifugo has the message
           400 if the channel or the message's shape is wrong
           403 if the secret isn't this user's for this session (one answer for
               every mismatch, so it doesn't say which)
           502 if Centrifugo can't be reached; the host retries

POST /api/sessions/{id}/viewers
  body:    { hostSecret }
  returns: 200 { viewers }    // connections on seg:<id>
           403, 502 as above
```

- **holler never sees the title or language.** The host builds the `Session` (title,
  language, `createdAt`, status) on its own device from the `sessionId`, and those
  details only ever travel inside encrypted messages.

- `sessionId` is 128 bits from `crypto/rand`, as 22 base64url characters. It can't be
  guessed.
- `hostSecret` = HMAC-SHA256(server key, input), where the input is the session ID
  and the user ID, each preceded by its length. Without the lengths, `"ab" + "cdef"`
  and `"abc" + "def"` would give the same input. The secret ties the session to the
  signed-in user who created it, so publishing needs both that user's login cookie and
  the secret. holler checks it without storing anything, so any holler copy can.
- holler checks a message's shape without reading it: `v` is a positive integer, `iv`
  is 12 bytes and `ct` at least 16 bytes (the GCM tag), both unpadded base64url, and
  `ct` is at most 16 KiB of text. It passes on exactly `{v, iv, ct}`, so nothing else
  reaches viewers. A newer `v` passes; viewers decide what they can read.
- The secret travels in the body, never the URL, so it can't end up in access logs.
- The host keeps `hostSecret` in memory only. Viewers never call the API.
- holler never receives the encryption key.

---

## 7. What lives where

| Data       | Host            | Viewer                  | holler     | Centrifugo (in Redis)             |
|------------|-----------------|-------------------------|------------|-----------------------------------|
| Session    | ✔ (memory)      | ✔ (memory)              | —          | last `session` message, 2 h (encrypted) |
| Segments   | ✔ (memory)      | ✔ from join on (memory) | —          | last `segment` message, 2 h (encrypted) |
| Encryption key | ✔ (memory)  | ✔ from the link (memory) | —         | —                                 |
| Host secret| ✔ (memory)      | —                       | derived, not stored | —                         |
| Messages in transit | sends (encrypted) | receives (encrypted) | passes on, not stored or read | last one per channel |
| Host login | signed cookie (browser) | —               | checks cookie, not stored | —                   |
| Audio      | provider only (stub ignores it) | —       | —          | —                                 |

Nothing is saved to disk in v1. If the host reloads the page, the session ends
(resuming is [fast-follow.md](fast-follow.md) section 6).

---

## Decisions

1. **Viewers see text from when they join**, plus the sentence in progress. No catch-up
   on join or reconnect.
2. **Open links for viewers.** No viewer accounts and no access control. Can be added
   later. The link carries the encryption key, so having the link is what lets someone
   read.
3. **Hosts sign in with OIDC.** Only signed-in users can create sessions. The demo uses
   self-hosted Pocket ID.
4. **Relay through a server, not peer-to-peer.** Reliability and simplicity come
   first. No WebRTC, STUN or TURN.
5. **End-to-end encrypted.** AES-256-GCM with a per-session key in the link's `#`
   part. The relay and holler can't read transcripts.
6. **Backend behind `HostTransport` / `ViewerTransport`.** The demo uses self-hosted,
   open-source Centrifugo. The host publishes through holler, which checks it's the
   host; viewers read from Centrifugo directly.
7. **JSON, not binary.** Easy to debug. Messages are small. The encrypted part is a
   base64url string inside the JSON.
8. **Transcription runs on the host's device** behind `TranscriptionProvider`: the
   browser's speech recognition, or the `LoremProvider` stub for demos and tests. A
   managed service is a separate step.

Still open: which managed transcription service, and where the demo is hosted.

Planned right after the demo, including transcript export, viewer access control and
translation: see [fast-follow.md](fast-follow.md). Viewers already ignore fields they
don't know, so new optional fields can be added without changing the existing model.
