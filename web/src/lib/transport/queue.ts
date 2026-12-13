// Shared by host transports: sends messages one at a time, in order, and
// retries a failed attempt until it succeeds or is refused (docs/data-model.md
// section 5, requirements 5 and 6). A later message never overtakes one that
// is still being retried.
//
// A retry after a lost reply can deliver a message twice. That is harmless:
// viewers drop a segment whose rev they already hold, and a repeated session
// message changes nothing.

import { TransportError } from "../protocol";

export interface Backoff {
  minMs: number;
  maxMs: number;
}

export const DEFAULT_BACKOFF: Backoff = { minMs: 500, maxMs: 10_000 };

/**
 * Delay before retry number `attempt` (0, 1, 2, …): doubling up to maxMs,
 * with "equal jitter" so many hosts that failed together don't retry
 * together.
 */
export function backoffDelay(attempt: number, b: Backoff, random = Math.random): number {
  const cap = Math.min(b.maxMs, b.minMs * 2 ** Math.min(attempt, 30));
  return cap / 2 + (random() * cap) / 2;
}

/** What happened to one attempt, for working out the connection state. */
export type Outcome = "ok" | "retry" | "fatal";

interface Item<T> {
  value: T;
  resolve: () => void;
  reject: (err: TransportError) => void;
}

/** Errors that aren't TransportErrors (such as fetch's network errors) are retried. */
function asTransportError(err: unknown): TransportError {
  if (err instanceof TransportError) return err;
  return new TransportError("retry", "network error");
}

export class PublishQueue<T> {
  readonly #send: (value: T) => Promise<void>;
  readonly #backoff: Backoff;
  readonly #onOutcome: (outcome: Outcome) => void;
  readonly #items: Item<T>[] = [];
  #running = false;
  #attempt = 0;
  #stopped: TransportError | null = null;
  #sleep: { timer: ReturnType<typeof setTimeout>; wake: () => void } | null = null;

  constructor(
    send: (value: T) => Promise<void>,
    opts: { backoff?: Backoff; onOutcome?: (outcome: Outcome) => void } = {},
  ) {
    this.#send = send;
    this.#backoff = opts.backoff ?? DEFAULT_BACKOFF;
    this.#onOutcome = opts.onOutcome ?? (() => {});
  }

  /** Whether the message at the front is waiting to be retried. */
  get retrying(): boolean {
    return this.#attempt > 0;
  }

  push(value: T): Promise<void> {
    if (this.#stopped) return Promise.reject(this.#stopped);
    return new Promise((resolve, reject) => {
      this.#items.push({ value, resolve, reject });
      void this.#run();
    });
  }

  /** Retries now instead of waiting out the backoff, such as when the network is back. */
  wake(): void {
    this.#sleep?.wake();
  }

  /** Stops sending and rejects every queued message with a "closed" error. */
  close(): void {
    this.fail(new TransportError("closed", "transport closed"));
  }

  /** Stops sending and rejects every queued message, and any later one, with err. */
  fail(err: TransportError): void {
    if (this.#stopped) return;
    this.#stopped = err;
    this.#sleep?.wake();
    for (const item of this.#items.splice(0)) item.reject(err);
  }

  async #run(): Promise<void> {
    if (this.#running) return;
    this.#running = true;
    try {
      while (this.#items.length > 0 && !this.#stopped) {
        const item = this.#items[0]!;
        try {
          await this.#send(item.value);
        } catch (e) {
          if (this.#stopped) return;
          const err = asTransportError(e);
          if (err.kind === "retry") {
            const delay = backoffDelay(this.#attempt++, this.#backoff);
            this.#onOutcome("retry");
            await this.#wait(delay);
            continue;
          }
          this.#items.shift();
          this.#attempt = 0;
          item.reject(err);
          if (err.kind === "fatal" || err.kind === "closed") {
            this.fail(err);
            this.#onOutcome("fatal");
          }
          continue;
        }
        if (this.#stopped) return;
        this.#items.shift();
        this.#attempt = 0;
        this.#onOutcome("ok");
        item.resolve();
      }
    } finally {
      this.#running = false;
    }
  }

  #wait(ms: number): Promise<void> {
    return new Promise((resolve) => {
      const wake = () => {
        clearTimeout(timer);
        this.#sleep = null;
        resolve();
      };
      const timer = setTimeout(wake, ms);
      this.#sleep = { timer, wake };
    });
  }
}
