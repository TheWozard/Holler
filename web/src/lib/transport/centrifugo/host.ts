// Host side of the Centrifugo backend (docs/data-model.md section 6). The host
// never connects to Centrifugo: it sends each encrypted message to holler,
// which checks the login cookie and host secret and publishes through
// Centrifugo's server API. The viewer count comes from holler too, polled.
//
// The host secret stays in this object's memory. It travels only in request
// bodies and never appears in errors.

import {
  TransportError,
  isSessionId,
  type ConnectionState,
  type HostTransport,
  type MessageKind,
  type SessionId,
  type WireMessage,
} from "../../protocol";
import { DEFAULT_BACKOFF, PublishQueue, type Backoff, type Outcome } from "../queue";
import { StateReporter } from "../state";

export interface CentrifugoHostOptions {
  /** holler's origin; "" (the default) for the page's own. */
  baseUrl?: string;
  /** Default: the global fetch. Tests pass their own. */
  fetch?: typeof fetch;
  /** How often to ask holler for the viewer count. Default 5 s. */
  viewerPollMs?: number;
  backoff?: Backoff;
  /** Default 10 s. */
  requestTimeoutMs?: number;
}

const CHANNELS: Record<MessageKind, "meta" | "seg"> = { session: "meta", segment: "seg" };

interface Publish {
  channel: "meta" | "seg";
  message: WireMessage;
}

/** Classifies a status code from holler (docs/data-model.md section 6). */
function errorFor(status: number): TransportError {
  if (status === 401 || status === 403) {
    return new TransportError("fatal", `holler refused the host (${status})`);
  }
  if (status === 408 || status === 429 || status >= 500) {
    return new TransportError("retry", `holler unavailable (${status})`);
  }
  return new TransportError("refused", `holler refused the message (${status})`);
}

export class CentrifugoHostTransport implements HostTransport {
  onViewerCount: (count: number) => void = () => {};
  onConnectionState: (state: ConnectionState) => void = () => {};

  readonly #baseUrl: string;
  readonly #fetch: typeof fetch;
  readonly #pollMs: number;
  readonly #timeoutMs: number;
  readonly #state = new StateReporter((s) => this.onConnectionState(s));
  readonly #queue: PublishQueue<Publish>;
  #session: { id: SessionId; secret: string } | null = null;
  #pollTimer: ReturnType<typeof setTimeout> | null = null;
  #pollFailing = false;
  #viewers: number | null = null;
  #done = false;

  constructor(opts: CentrifugoHostOptions = {}) {
    this.#baseUrl = opts.baseUrl ?? "";
    this.#fetch = opts.fetch ?? globalThis.fetch.bind(globalThis);
    this.#pollMs = opts.viewerPollMs ?? 5_000;
    this.#timeoutMs = opts.requestTimeoutMs ?? 10_000;
    this.#queue = new PublishQueue((p) => this.#publishNow(p), {
      backoff: opts.backoff ?? DEFAULT_BACKOFF,
      onOutcome: (o) => this.#outcome(o),
    });
  }

  /** Not retried: the host asked to start, so a failure goes back to them. */
  async createSession(): Promise<SessionId> {
    if (this.#session || this.#done) throw new Error("createSession called twice");
    this.#state.set("connecting");
    let body: unknown;
    try {
      body = await this.#post("/api/sessions", undefined);
    } catch (e) {
      this.#state.set("disconnected");
      throw e;
    }
    const { sessionId, hostSecret } = (body ?? {}) as Record<string, unknown>;
    if (!isSessionId(sessionId) || typeof hostSecret !== "string" || hostSecret === "") {
      this.#state.set("disconnected");
      throw new TransportError("retry", "unexpected reply from holler");
    }
    this.#session = { id: sessionId, secret: hostSecret };
    this.#state.set("connected");
    this.#schedulePoll(0);
    return sessionId;
  }

  publish(kind: MessageKind, message: WireMessage): Promise<void> {
    if (!this.#session) return Promise.reject(new Error("publish before createSession"));
    return this.#queue.push({ channel: CHANNELS[kind], message });
  }

  async close(): Promise<void> {
    this.#stop();
    this.#queue.close();
    this.#state.set("disconnected");
  }

  #stop(): void {
    this.#done = true;
    if (this.#pollTimer !== null) clearTimeout(this.#pollTimer);
    this.#pollTimer = null;
  }

  async #publishNow(p: Publish): Promise<void> {
    const s = this.#session!;
    await this.#post(`/api/sessions/${encodeURIComponent(s.id)}/messages`, {
      hostSecret: s.secret,
      channel: p.channel,
      message: { v: p.message.v, iv: p.message.iv, ct: p.message.ct },
    });
  }

  #schedulePoll(ms: number): void {
    if (this.#done) return;
    this.#pollTimer = setTimeout(() => void this.#poll(), ms);
  }

  async #poll(): Promise<void> {
    const s = this.#session!;
    try {
      const body = await this.#post(`/api/sessions/${encodeURIComponent(s.id)}/viewers`, {
        hostSecret: s.secret,
      });
      const viewers = ((body ?? {}) as Record<string, unknown>).viewers;
      if (this.#done) return;
      if (!Number.isSafeInteger(viewers) || (viewers as number) < 0) {
        throw new TransportError("retry", "unexpected reply from holler");
      }
      this.#pollFailing = false;
      this.#update();
      if (viewers !== this.#viewers) {
        this.#viewers = viewers as number;
        this.onViewerCount(this.#viewers);
      }
    } catch (e) {
      if (this.#done) return;
      if (e instanceof TransportError && e.kind === "fatal") {
        this.#fail(e);
        return;
      }
      this.#pollFailing = true;
      this.#update();
    }
    this.#schedulePoll(this.#pollMs);
  }

  #outcome(o: Outcome): void {
    // The queue has already stopped itself on a fatal error.
    if (o === "fatal") this.#fail(null);
    else this.#update();
  }

  /** Signed out or not this session's host: nothing will succeed now. */
  #fail(err: TransportError | null): void {
    this.#stop();
    if (err) this.#queue.fail(err);
    this.#state.set("disconnected");
  }

  #update(): void {
    if (this.#done) return;
    this.#state.set(this.#queue.retrying || this.#pollFailing ? "reconnecting" : "connected");
  }

  /** POSTs JSON to holler. Throws a TransportError; never includes the body. */
  async #post(path: string, body: unknown): Promise<unknown> {
    let res: Response;
    try {
      res = await this.#fetch(this.#baseUrl + path, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: body === undefined ? undefined : JSON.stringify(body),
        credentials: "same-origin",
        cache: "no-store",
        // holler's API never redirects; a redirect means something in
        // between is wrong, and the body must not follow it anywhere.
        redirect: "error",
        signal: AbortSignal.timeout(this.#timeoutMs),
      });
    } catch {
      throw new TransportError("retry", "can't reach holler");
    }
    if (!res.ok) {
      await res.body?.cancel();
      throw errorFor(res.status);
    }
    if (res.status === 204) return undefined;
    try {
      return await res.json();
    } catch {
      throw new TransportError("retry", "unexpected reply from holler");
    }
  }
}
