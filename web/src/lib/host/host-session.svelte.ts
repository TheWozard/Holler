// A live session on the host's device: provider results become segments,
// merged to one publish per 250 ms, encrypted and sent through the transport
// (docs/data-model.md sections 2–5). The session's title and language stay
// on this device and travel only inside encrypted messages.

import { SecureHost, newSessionLink } from "../crypto";
import {
  TransportError,
  type ConnectionState,
  type HostMessage,
  type HostTransport,
  type Segment,
  type Session,
} from "../protocol";
import type { TranscriptionProvider } from "../provider/types";
import { SegmentBuilder, SegmentMerger } from "../transcript";

export type HostStatus = "idle" | "starting" | "live" | "ending" | "ended" | "failed";

export interface HostSessionOptions {
  transport: HostTransport;
  provider: TranscriptionProvider;
  /** The app's origin, for the join link. */
  origin: string;
  /** BCP 47 tag of the spoken language. */
  language: string;
  now?: () => number;
  /**
   * How often to send the session message again, so viewers who join late
   * still get it: Centrifugo keeps the last message for 2 h. Default 30 min.
   */
  republishMs?: number;
}

export class HostSession {
  status = $state<HostStatus>("idle");
  connection = $state<ConnectionState>("connecting");
  viewers = $state(0);
  segments = $state<Segment[]>([]);
  joinUrl = $state<string | null>(null);
  error = $state<string | null>(null);
  /** Set when the provider has stopped while the session is live, such as when the microphone is blocked. */
  providerError = $state<string | null>(null);

  readonly #opts: HostSessionOptions;
  readonly #now: () => number;
  #session: Session | null = null;
  #secure: SecureHost | null = null;
  #merger: SegmentMerger | null = null;
  #republish: ReturnType<typeof setInterval> | null = null;

  constructor(opts: HostSessionOptions) {
    this.#opts = opts;
    this.#now = opts.now ?? Date.now;
  }

  async start(title?: string): Promise<void> {
    if (this.status !== "idle") throw new Error("start called twice");
    this.status = "starting";
    const { transport, provider } = this.#opts;
    transport.onConnectionState = (s) => {
      this.connection = s;
      if (s === "disconnected" && this.status === "live") {
        this.#fail("Holler stopped accepting this session. Sign in again and start a new one.");
      }
    };
    transport.onViewerCount = (n) => {
      this.viewers = n;
      if (this.status === "live") this.#sendSession();
    };

    let sessionId: string;
    try {
      sessionId = await transport.createSession();
    } catch {
      this.status = "failed";
      this.error = "Couldn't start the session. Check your connection and try again.";
      return;
    }
    const { key, joinUrl } = await newSessionLink(this.#opts.origin, sessionId);
    this.joinUrl = joinUrl;
    const trimmed = title?.trim();
    this.#session = {
      id: sessionId,
      ...(trimmed ? { title: trimmed } : {}),
      language: this.#opts.language,
      createdAt: this.#now(),
      status: "live",
    };
    this.#secure = new SecureHost(transport, key, sessionId);
    this.status = "live";
    this.#sendSession();

    const builder = new SegmentBuilder();
    const merger = new SegmentMerger((segment) => this.#send({ type: "segment", segment }));
    this.#merger = merger;
    provider.onResult = (r) => {
      if (this.status !== "live" && this.status !== "ending") return;
      const segment = builder.apply(r);
      this.#show(segment);
      merger.push(segment);
    };
    provider.onError = (message) => {
      if (this.status === "live") this.providerError = message;
    };
    provider.start(null, this.#opts.language);
    this.#republish = setInterval(() => this.#sendSession(), this.#opts.republishMs ?? 30 * 60_000);
  }

  /** Starts the provider again after it reported an error. */
  retryProvider(): void {
    if (this.status !== "live" || this.providerError === null) return;
    this.providerError = null;
    this.#opts.provider.start(null, this.#opts.language);
  }

  /** Sends what's left, then "ended" as the last message, then closes. */
  async end(): Promise<void> {
    if (this.status !== "live") return;
    this.status = "ending";
    this.providerError = null;
    this.#opts.provider.stop();
    this.#merger?.flush();
    this.#stopTimers();
    this.#session = { ...this.#session!, status: "ended" };
    try {
      await this.#secure!.send(this.#sessionMessage());
    } catch {
      // Nothing more to do: the transport has stopped either way.
    }
    await this.#opts.transport.close();
    this.status = "ended";
  }

  #sessionMessage(): HostMessage {
    return { type: "session", session: this.#session!, viewerCount: this.viewers };
  }

  #sendSession(): void {
    this.#send(this.#sessionMessage());
  }

  #send(message: HostMessage): void {
    this.#secure!.send(message).catch((err: unknown) => {
      // A refused message is dropped; a refused host ends the session.
      if (err instanceof TransportError && err.kind === "fatal" && this.status === "live") {
        this.#fail("Holler stopped accepting this session. Sign in again and start a new one.");
      }
    });
  }

  #show(segment: Segment): void {
    const i = this.segments.findIndex((s) => s.id === segment.id);
    if (i === -1) this.segments.push(segment);
    else this.segments[i] = segment;
  }

  #fail(message: string): void {
    this.status = "failed";
    this.error = message;
    this.#opts.provider.stop();
    this.#stopTimers();
    void this.#opts.transport.close();
  }

  #stopTimers(): void {
    this.#merger?.dispose();
    if (this.#republish !== null) clearInterval(this.#republish);
    this.#republish = null;
  }
}
