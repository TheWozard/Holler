// Host side: limits segment publishing to one per interval
// (docs/data-model.md section 4). Interim updates wait and replace each
// other, so many in one interval produce one publish of the latest. A final
// update goes out at once.

import type { Segment } from "../protocol";

export const DEFAULT_MERGE_MS = 250;

export class SegmentMerger {
  readonly #publish: (segment: Segment) => void;
  readonly #intervalMs: number;
  #pending: Segment | null = null;
  #timer: ReturnType<typeof setTimeout> | null = null;

  constructor(publish: (segment: Segment) => void, intervalMs = DEFAULT_MERGE_MS) {
    this.#publish = publish;
    this.#intervalMs = intervalMs;
  }

  push(segment: Segment): void {
    if (segment.final) {
      // A pending update for an earlier segment still goes out first, to
      // keep the order; one for this segment is replaced by the final.
      if (this.#pending && this.#pending.id !== segment.id) this.flush();
      this.#cancel();
      this.#publish(segment);
      return;
    }
    if (this.#pending && this.#pending.id !== segment.id) this.flush();
    this.#pending = segment;
    this.#timer ??= setTimeout(() => this.flush(), this.#intervalMs);
  }

  /** Publishes any pending update now, such as before ending a session. */
  flush(): void {
    const pending = this.#pending;
    this.#cancel();
    if (pending) this.#publish(pending);
  }

  /** Drops any pending update without publishing it. */
  dispose(): void {
    this.#cancel();
  }

  #cancel(): void {
    if (this.#timer !== null) clearTimeout(this.#timer);
    this.#timer = null;
    this.#pending = null;
  }
}
