import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Segment } from "../protocol";
import { SegmentMerger } from "./merger";

const seg = (id: number, rev: number, final = false): Segment => ({
  id,
  text: `s${id} r${rev}`,
  final,
  startMs: 0,
  endMs: 0,
  rev,
});

describe("SegmentMerger", () => {
  let published: Segment[];
  let merger: SegmentMerger;

  beforeEach(() => {
    vi.useFakeTimers();
    published = [];
    merger = new SegmentMerger((s) => published.push(s), 250);
  });
  afterEach(() => {
    merger.dispose();
    vi.useRealTimers();
  });

  it("turns many interim updates in 250 ms into one publish of the latest", () => {
    for (let rev = 0; rev < 10; rev++) {
      merger.push(seg(0, rev));
      vi.advanceTimersByTime(20);
    }
    expect(published).toEqual([]);
    vi.advanceTimersByTime(250);
    expect(published).toEqual([seg(0, 9)]);
  });

  it("publishes at most once per interval under a steady stream", () => {
    for (let rev = 0; rev < 100; rev++) {
      merger.push(seg(0, rev));
      vi.advanceTimersByTime(10); // 1 second in all
    }
    vi.advanceTimersByTime(250);
    expect(published.length).toBeLessThanOrEqual(5);
    expect(published.at(-1)).toEqual(seg(0, 99));
  });

  it("publishes a final update immediately, replacing a pending interim", () => {
    merger.push(seg(0, 0));
    merger.push(seg(0, 1, true));
    expect(published).toEqual([seg(0, 1, true)]);
    vi.advanceTimersByTime(1000);
    expect(published).toEqual([seg(0, 1, true)]);
  });

  it("keeps order when a pending update belongs to an earlier segment", () => {
    merger.push(seg(0, 3));
    merger.push(seg(1, 0, true));
    expect(published).toEqual([seg(0, 3), seg(1, 0, true)]);
  });

  it("flushes a pending update on request", () => {
    merger.push(seg(0, 0));
    merger.flush();
    expect(published).toEqual([seg(0, 0)]);
    vi.advanceTimersByTime(1000);
    expect(published).toHaveLength(1);
  });

  it("drops a pending update on dispose", () => {
    merger.push(seg(0, 0));
    merger.dispose();
    vi.advanceTimersByTime(1000);
    expect(published).toEqual([]);
  });
});
