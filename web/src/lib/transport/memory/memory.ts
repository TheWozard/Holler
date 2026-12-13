// An in-memory transport pair for tests. MemoryRelay plays the backend and
// meets the same six requirements as Centrifugo (docs/data-model.md section
// 5), including "the last message on each channel first" for a new or
// returning viewer. Each transport sits behind a Link that tests can cut and
// restore to act out a dropped connection.

import {
  TransportError,
  type ConnectionState,
  type HostTransport,
  type MessageKind,
  type SessionId,
  type ViewerTransport,
  type WireMessage,
} from "../../protocol";
import { DEFAULT_BACKOFF, PublishQueue, type Backoff } from "../queue";
import { StateReporter } from "../state";

/** One transport's network connection. */
export class Link {
  #up = true;
  readonly #listeners = new Set<(up: boolean) => void>();

  get up(): boolean {
    return this.#up;
  }

  cut(): void {
    this.#set(false);
  }

  restore(): void {
    this.#set(true);
  }

  listen(fn: (up: boolean) => void): () => void {
    this.#listeners.add(fn);
    return () => this.#listeners.delete(fn);
  }

  #set(up: boolean): void {
    if (up === this.#up) return;
    this.#up = up;
    for (const fn of [...this.#listeners]) fn(up);
  }
}

const KINDS: readonly MessageKind[] = ["session", "segment"];

interface Stream {
  offset: number;
  last: WireMessage | null;
}

interface RelaySession {
  secret: object;
  streams: Record<MessageKind, Stream>;
  viewers: Set<MemoryViewerTransport>;
  hosts: Set<MemoryHostTransport>;
}

const ALPHABET = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_";

function newSessionId(): SessionId {
  const bytes = crypto.getRandomValues(new Uint8Array(22));
  return Array.from(bytes, (b) => ALPHABET[b % 64]).join("");
}

export class MemoryRelay {
  readonly #sessions = new Map<SessionId, RelaySession>();

  host(opts: { link?: Link; backoff?: Backoff } = {}): MemoryHostTransport {
    return new MemoryHostTransport(this, opts.link ?? new Link(), opts.backoff ?? DEFAULT_BACKOFF);
  }

  viewer(opts: { link?: Link } = {}): MemoryViewerTransport {
    return new MemoryViewerTransport(this, opts.link ?? new Link());
  }

  /** @internal */
  create(host: MemoryHostTransport): { id: SessionId; secret: object } {
    const id = newSessionId();
    const secret = {};
    this.#sessions.set(id, {
      secret,
      streams: { session: { offset: 0, last: null }, segment: { offset: 0, last: null } },
      viewers: new Set(),
      hosts: new Set([host]),
    });
    return { id, secret };
  }

  /** @internal Refuses anyone without the session's secret. */
  publish(id: SessionId, secret: object, kind: MessageKind, msg: WireMessage): void {
    const s = this.#owned(id, secret);
    const stream = s.streams[kind];
    stream.offset++;
    stream.last = { v: msg.v, iv: msg.iv, ct: msg.ct };
    for (const v of s.viewers) v.deliver(kind, stream.offset, stream.last);
  }

  /** @internal */
  viewerCount(id: SessionId, secret: object): number {
    return this.#owned(id, secret).viewers.size;
  }

  /**
   * @internal Adds a viewer and sends it the last message on each stream
   * that is newer than what it has seen.
   */
  subscribe(id: SessionId, viewer: MemoryViewerTransport, seen: Record<MessageKind, number>): void {
    const s = this.#session(id);
    s.viewers.add(viewer);
    for (const kind of KINDS) {
      const stream = s.streams[kind];
      if (stream.last && stream.offset > seen[kind]) viewer.deliver(kind, stream.offset, stream.last);
    }
    this.#countChanged(s);
  }

  /** @internal */
  unsubscribe(id: SessionId, viewer: MemoryViewerTransport): void {
    const s = this.#sessions.get(id);
    if (s?.viewers.delete(viewer)) this.#countChanged(s);
  }

  #countChanged(s: RelaySession): void {
    for (const h of s.hosts) h.viewersChanged();
  }

  #session(id: SessionId): RelaySession {
    let s = this.#sessions.get(id);
    if (!s) {
      // Like Centrifugo, anyone may subscribe to any session ID; nothing
      // arrives unless its host publishes.
      s = {
        secret: {},
        streams: { session: { offset: 0, last: null }, segment: { offset: 0, last: null } },
        viewers: new Set(),
        hosts: new Set(),
      };
      this.#sessions.set(id, s);
    }
    return s;
  }

  #owned(id: SessionId, secret: object): RelaySession {
    const s = this.#sessions.get(id);
    if (!s || s.secret !== secret) throw new TransportError("fatal", "not this session's host");
    return s;
  }
}

export class MemoryHostTransport implements HostTransport {
  onViewerCount: (count: number) => void = () => {};
  onConnectionState: (state: ConnectionState) => void = () => {};

  readonly #relay: MemoryRelay;
  readonly #link: Link;
  readonly #state = new StateReporter((s) => this.onConnectionState(s));
  readonly #queue: PublishQueue<{ kind: MessageKind; msg: WireMessage }>;
  #session: { id: SessionId; secret: object } | null = null;
  #viewers: number | null = null;
  #unlisten: (() => void) | null = null;
  #done = false;

  /** @internal Use MemoryRelay.host(). */
  constructor(relay: MemoryRelay, link: Link, backoff: Backoff) {
    this.#relay = relay;
    this.#link = link;
    this.#queue = new PublishQueue(
      async ({ kind, msg }) => {
        if (!this.#link.up) throw new TransportError("retry", "link down");
        this.#relay.publish(this.#session!.id, this.#session!.secret, kind, msg);
      },
      {
        backoff,
        onOutcome: (o) => (o === "fatal" ? void this.close() : this.#update()),
      },
    );
  }

  async createSession(): Promise<SessionId> {
    if (this.#session || this.#done) throw new Error("createSession called twice");
    this.#state.set("connecting");
    if (!this.#link.up) {
      this.#state.set("disconnected");
      throw new TransportError("retry", "link down");
    }
    this.#session = this.#relay.create(this);
    this.#unlisten = this.#link.listen((up) => {
      if (up) {
        this.#queue.wake();
        this.viewersChanged();
      }
      this.#update();
    });
    this.#update();
    this.viewersChanged();
    return this.#session.id;
  }

  publish(kind: MessageKind, msg: WireMessage): Promise<void> {
    if (!this.#session) return Promise.reject(new Error("publish before createSession"));
    return this.#queue.push({ kind, msg });
  }

  async close(): Promise<void> {
    this.#done = true;
    this.#unlisten?.();
    this.#queue.close();
    this.#state.set("disconnected");
  }

  /** @internal Called by the relay. */
  viewersChanged(): void {
    if (this.#done || !this.#session || !this.#link.up) return;
    const n = this.#relay.viewerCount(this.#session.id, this.#session.secret);
    if (n === this.#viewers) return;
    this.#viewers = n;
    queueMicrotask(() => {
      if (!this.#done) this.onViewerCount(n);
    });
  }

  #update(): void {
    if (this.#done) return;
    this.#state.set(this.#link.up && !this.#queue.retrying ? "connected" : "reconnecting");
  }
}

export class MemoryViewerTransport implements ViewerTransport {
  onMessage: (msg: unknown) => void = () => {};
  onConnectionState: (state: ConnectionState) => void = () => {};

  readonly #relay: MemoryRelay;
  readonly #link: Link;
  readonly #state = new StateReporter((s) => this.onConnectionState(s));
  readonly #seen: Record<MessageKind, number> = { session: 0, segment: 0 };
  #id: SessionId | null = null;
  #subscribed = false;
  #everConnected = false;
  #unlisten: (() => void) | null = null;
  #joined: { resolve: () => void; reject: (e: TransportError) => void } | null = null;
  #done = false;

  /** @internal Use MemoryRelay.viewer(). */
  constructor(relay: MemoryRelay, link: Link) {
    this.#relay = relay;
    this.#link = link;
  }

  join(sessionId: SessionId): Promise<void> {
    if (this.#id || this.#done) return Promise.reject(new Error("join called twice"));
    this.#id = sessionId;
    this.#state.set("connecting");
    const joined = new Promise<void>((resolve, reject) => (this.#joined = { resolve, reject }));
    this.#unlisten = this.#link.listen((up) => (up ? this.#connect() : this.#drop()));
    if (this.#link.up) this.#connect();
    return joined;
  }

  async leave(): Promise<void> {
    if (this.#done) return;
    this.#done = true;
    this.#unlisten?.();
    this.#joined?.reject(new TransportError("closed", "left before joining"));
    this.#joined = null;
    if (this.#subscribed && this.#id) this.#relay.unsubscribe(this.#id, this);
    this.#subscribed = false;
    this.#state.set("disconnected");
  }

  /** @internal Called by the relay. Delivered asynchronously, in order. */
  deliver(kind: MessageKind, offset: number, msg: WireMessage): void {
    queueMicrotask(() => {
      if (this.#done || !this.#subscribed || offset <= this.#seen[kind]) return;
      this.#seen[kind] = offset;
      this.onMessage({ ...msg });
    });
  }

  #connect(): void {
    // A moment later, as a real reconnect would be.
    queueMicrotask(() => {
      if (this.#done || this.#subscribed || !this.#link.up) return;
      this.#subscribed = true;
      this.#relay.subscribe(this.#id!, this, this.#seen);
      this.#everConnected = true;
      this.#state.set("connected");
      this.#joined?.resolve();
      this.#joined = null;
    });
  }

  #drop(): void {
    if (this.#done) return;
    if (this.#subscribed) this.#relay.unsubscribe(this.#id!, this);
    this.#subscribed = false;
    this.#state.set(this.#everConnected ? "reconnecting" : "connecting");
  }
}
