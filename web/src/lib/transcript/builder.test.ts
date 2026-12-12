import { describe, expect, it } from "vitest";
import { SegmentBuilder } from "./builder";

const r = (text: string, final: boolean, startMs: number, endMs: number) => ({
  text,
  final,
  startMs,
  endMs,
});

describe("SegmentBuilder", () => {
  it("revises the open segment, then closes it, then opens the next", () => {
    const b = new SegmentBuilder();
    expect(b.apply(r("Hel", false, 0, 300))).toEqual({
      id: 0, text: "Hel", final: false, startMs: 0, endMs: 300, rev: 0,
    });
    expect(b.apply(r("Hello", false, 0, 600))).toMatchObject({ id: 0, text: "Hello", rev: 1 });
    expect(b.apply(r("Hello.", true, 0, 900))).toMatchObject({
      id: 0, text: "Hello.", final: true, rev: 2, endMs: 900,
    });
    expect(b.apply(r("Next", false, 900, 1200))).toMatchObject({
      id: 1, text: "Next", final: false, startMs: 900, rev: 0,
    });
  });

  it("makes a final result with no open segment its own segment", () => {
    const b = new SegmentBuilder();
    expect(b.apply(r("Yes.", true, 0, 300))).toMatchObject({ id: 0, final: true, rev: 0 });
    expect(b.apply(r("No.", true, 300, 600))).toMatchObject({ id: 1, final: true, rev: 0 });
  });

  it("keeps the segment's start time while it is revised", () => {
    const b = new SegmentBuilder();
    b.apply(r("a", false, 100, 200));
    expect(b.apply(r("a b", false, 999, 400))).toMatchObject({ startMs: 100, endMs: 400 });
  });

  it("never ends a segment before it starts", () => {
    const b = new SegmentBuilder();
    expect(b.apply(r("odd", false, 500, 100))).toMatchObject({ startMs: 500, endMs: 500 });
  });
});
