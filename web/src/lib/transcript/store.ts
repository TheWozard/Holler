// The viewer's copy of the transcript (docs/data-model.md section 2).
// Viewers never splice text: each update replaces a whole segment.

import type { Segment, SegmentId } from "../protocol";

export class SegmentStore {
  #segments = new Map<SegmentId, Segment>();

  /**
   * Applies an update. Returns whether anything changed. Dropped: a `rev` no
   * higher than the one held, and any change to a final segment.
   */
  apply(update: Segment): boolean {
    const held = this.#segments.get(update.id);
    if (held && (held.final || update.rev <= held.rev)) return false;

    this.#segments.set(update.id, update);

    // At most one segment is non-final: the one being spoken. Once a later
    // segment exists, the host has moved on, so an earlier one that is still
    // open (its final update was missed) will never change again.
    for (const [id, s] of this.#segments) {
      if (id < update.id && !s.final) this.#segments.set(id, { ...s, final: true });
    }
    return true;
  }

  /** Segments in render order. */
  segments(): Segment[] {
    return [...this.#segments.values()].sort((a, b) => a.id - b.id);
  }
}
