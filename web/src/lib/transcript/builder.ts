// Host side: turns provider results into segment updates.

import type { Segment } from "../protocol";
import type { ProviderResult } from "../provider/types";

export class SegmentBuilder {
  #nextId = 0;
  #open: Segment | null = null;

  /**
   * Returns the segment update for a provider result. A non-final result
   * revises the open segment, or opens one; a final result closes it.
   */
  apply(r: ProviderResult): Segment {
    const open = this.#open;
    const segment: Segment = open
      ? { ...open, text: r.text, final: r.final, endMs: r.endMs, rev: open.rev + 1 }
      : {
          id: this.#nextId++,
          text: r.text,
          final: r.final,
          startMs: r.startMs,
          endMs: r.endMs,
          rev: 0,
        };
    // A provider could report an end before the start; keep the segment valid.
    segment.endMs = Math.max(segment.startMs, segment.endMs);
    this.#open = segment.final ? null : segment;
    return segment;
  }
}
