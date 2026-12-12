import { describe, expect, it } from "vitest";
import type { Segment } from "../protocol";
import { SegmentStore } from "./store";

const seg = (id: number, rev: number, text: string, final = false): Segment => ({
  id,
  text,
  final,
  startMs: id * 1000,
  endMs: id * 1000 + 500,
  rev,
});

describe("SegmentStore", () => {
  it("replaces a segment with a higher rev", () => {
    const store = new SegmentStore();
    expect(store.apply(seg(0, 0, "Hel"))).toBe(true);
    expect(store.apply(seg(0, 1, "Hello"))).toBe(true);
    expect(store.segments().map((s) => s.text)).toEqual(["Hello"]);
  });

  it("drops a lower or equal rev", () => {
    const store = new SegmentStore();
    store.apply(seg(0, 2, "Hello th"));
    expect(store.apply(seg(0, 1, "Hello"))).toBe(false);
    expect(store.apply(seg(0, 2, "Replayed"))).toBe(false);
    expect(store.segments().map((s) => s.text)).toEqual(["Hello th"]);
  });

  it("never changes a final segment", () => {
    const store = new SegmentStore();
    store.apply(seg(0, 3, "Hello there.", true));
    expect(store.apply(seg(0, 4, "Changed", false))).toBe(false);
    expect(store.apply(seg(0, 9, "Changed", true))).toBe(false);
    expect(store.segments()).toEqual([seg(0, 3, "Hello there.", true)]);
  });

  it("keeps at most one non-final segment", () => {
    const store = new SegmentStore();
    store.apply(seg(0, 0, "Missed its final"));
    store.apply(seg(1, 0, "Now speaking"));
    const open = store.segments().filter((s) => !s.final);
    expect(open.map((s) => s.id)).toEqual([1]);
    // The closed one keeps its text and can't be changed any more.
    expect(store.segments()[0]?.text).toBe("Missed its final");
    expect(store.apply(seg(0, 5, "Late"))).toBe(false);
  });

  it("renders in id order whatever the arrival order", () => {
    const store = new SegmentStore();
    store.apply(seg(5, 0, "five", true));
    store.apply(seg(2, 0, "two", true));
    store.apply(seg(9, 0, "nine"));
    expect(store.segments().map((s) => s.id)).toEqual([2, 5, 9]);
  });
});
