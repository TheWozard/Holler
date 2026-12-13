// Viewer side of the Centrifugo backend (docs/data-model.md section 6): an
// anonymous WebSocket connection subscribed to meta:<id> and seg:<id>.
//
// The first subscribe asks to recover from the start of the stream (offset
// 0, no epoch). With history size 1 and cache recovery, Centrifugo answers
// with the last message on each channel, so a new viewer sees the title and
// the sentence in progress. A plain first subscribe would get nothing. On a
// reconnect the client recovers from where it was, which again gives the last
// message if it missed any.

import { Centrifuge, type Subscription } from "centrifuge";
import {
  TransportError,
  isSessionId,
  type ConnectionState,
  type SessionId,
  type ViewerTransport,
} from "../../protocol";
import { StateReporter } from "../state";

export interface CentrifugoViewerOptions {
  /** The WebSocket endpoint, e.g. wss://holler.example/connection/websocket. */
  url: string;
  /** Default: the global WebSocket. Tests pass their own. */
  websocket?: typeof WebSocket;
  /** Reconnect backoff. Defaults 500 ms to 10 s. */
  minReconnectDelayMs?: number;
  maxReconnectDelayMs?: number;
}

/** Asks for recovery from the start: Centrifugo sends the last message. */
const FROM_START = { offset: 0, epoch: "" };

export class CentrifugoViewerTransport implements ViewerTransport {
  onMessage: (msg: unknown) => void = () => {};
  onConnectionState: (state: ConnectionState) => void = () => {};

  readonly #opts: CentrifugoViewerOptions;
  readonly #state = new StateReporter((s) => this.onConnectionState(s));
  #client: Centrifuge | null = null;
  #subs: Subscription[] = [];
  #everConnected = false;
  #done = false;
  /** Rejects a join still waiting to subscribe. */
  #abortJoin: ((err: TransportError) => void) | null = null;

  constructor(opts: CentrifugoViewerOptions) {
    this.#opts = opts;
  }

  join(sessionId: SessionId): Promise<void> {
    if (this.#client || this.#done) return Promise.reject(new Error("join called twice"));
    if (!isSessionId(sessionId)) {
      return Promise.reject(new TransportError("refused", "not a session ID"));
    }
    const client = new Centrifuge(this.#opts.url, {
      websocket: this.#opts.websocket ?? globalThis.WebSocket,
      minReconnectDelay: this.#opts.minReconnectDelayMs ?? 500,
      maxReconnectDelay: this.#opts.maxReconnectDelayMs ?? 10_000,
    });
    this.#client = client;
    this.#subs = [`meta:${sessionId}`, `seg:${sessionId}`].map((channel) =>
      client.newSubscription(channel, { since: FROM_START }),
    );
    this.#state.set("connecting");

    return new Promise<void>((resolve, reject) => {
      let settled = false;
      this.#abortJoin = (err) => {
        if (!settled) {
          settled = true;
          reject(err);
        }
      };
      const update = () => {
        if (this.#done) return;
        const up =
          client.state === "connected" && this.#subs.every((s) => s.state === "subscribed");
        if (up) {
          this.#everConnected = true;
          this.#state.set("connected");
          if (!settled) {
            settled = true;
            resolve();
          }
        } else {
          this.#state.set(this.#everConnected ? "reconnecting" : "connecting");
        }
      };
      const fail = (err: TransportError) => {
        if (!this.#done) this.#shutdown(err);
      };

      client.on("connecting", update);
      client.on("connected", update);
      // Only for errors Centrifugo says not to retry; leave() sets #done first.
      client.on("disconnected", (ctx) =>
        fail(new TransportError("refused", `disconnected by Centrifugo (${ctx.code})`)),
      );
      for (const sub of this.#subs) {
        sub.on("subscribing", update);
        sub.on("subscribed", update);
        sub.on("unsubscribed", (ctx) =>
          fail(new TransportError("refused", `subscription refused (${ctx.code})`)),
        );
        sub.on("publication", (ctx) => {
          if (!this.#done) this.onMessage(ctx.data as unknown);
        });
        sub.subscribe();
      }
      client.connect();
    });
  }

  async leave(): Promise<void> {
    this.#shutdown(new TransportError("closed", "left before joining"));
  }

  #shutdown(err: TransportError): void {
    if (this.#done) return;
    this.#done = true;
    this.#abortJoin?.(err);
    this.#abortJoin = null;
    const client = this.#client;
    if (client) {
      for (const sub of this.#subs) {
        sub.removeAllListeners();
        client.removeSubscription(sub);
      }
      client.removeAllListeners();
      client.disconnect();
    }
    this.#subs = [];
    this.#state.set("disconnected");
  }
}
