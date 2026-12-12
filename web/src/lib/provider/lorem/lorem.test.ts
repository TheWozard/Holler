import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ProviderResult } from "../types";
import { LoremProvider } from "./lorem";

describe("LoremProvider", () => {
  let results: ProviderResult[];

  beforeEach(() => {
    vi.useFakeTimers();
    results = [];
  });
  afterEach(() => vi.useRealTimers());

  const make = (opts: ConstructorParameters<typeof LoremProvider>[0] = {}) => {
    const p = new LoremProvider(opts);
    p.onResult = (r) => results.push(r);
    return p;
  };

  it("adds one word every 300 ms by default, as interim results", () => {
    const p = make();
    p.start(null, "en-US");
    vi.advanceTimersByTime(299);
    expect(results).toHaveLength(0);
    vi.advanceTimersByTime(1);
    expect(results).toHaveLength(1);
    vi.advanceTimersByTime(600);
    expect(results.map((r) => r.text.split(" ").length)).toEqual([1, 2, 3]);
    expect(results.every((r) => !r.final)).toBe(true);
    p.stop();
  });

  it("ends each utterance after 8 to 20 words, then starts a new one", () => {
    const p = make({ wordIntervalMs: 10 });
    p.start(null, "en-US");
    vi.advanceTimersByTime(10 * 2000);
    p.stop();

    const finals = results.filter((r) => r.final);
    expect(finals.length).toBeGreaterThan(50);
    // The last final may be cut short by stop().
    for (const f of finals.slice(0, -1)) {
      const words = f.text.split(" ").length;
      expect(words).toBeGreaterThanOrEqual(8);
      expect(words).toBeLessThanOrEqual(20);
    }
    const after = results[results.indexOf(finals[0]!) + 1];
    expect(after?.text.split(" ")).toHaveLength(1);
  });

  it("uses the word count settings", () => {
    const p = make({ wordIntervalMs: 10, minWords: 3, maxWords: 3 });
    p.start(null, "en-US");
    vi.advanceTimersByTime(60);
    p.stop();
    expect(results.map((r) => r.final)).toEqual([false, false, true, false, false, true]);
  });

  it("reports audio times that start with the utterance and grow", () => {
    const p = make({ wordIntervalMs: 100, minWords: 2, maxWords: 2 });
    p.start(null, "en-US");
    vi.advanceTimersByTime(400);
    p.stop();
    expect(results.map((r) => [r.startMs, r.endMs])).toEqual([
      [0, 100],
      [0, 200],
      [200, 300],
      [200, 400],
    ]);
  });

  it("emits nothing after stop, and a final for the utterance in progress", () => {
    const p = make({ minWords: 20, maxWords: 20 });
    p.start(null, "en-US");
    vi.advanceTimersByTime(900);
    p.stop();
    expect(results.at(-1)?.final).toBe(true);
    const count = results.length;
    vi.advanceTimersByTime(10_000);
    expect(results).toHaveLength(count);
  });

  it("is repeatable with a seeded random source", () => {
    const run = () => {
      results = [];
      let x = 0;
      const p = make({ random: () => (x = (x * 9301 + 49297) % 233280) / 233280 });
      p.start(null, "en-US");
      vi.advanceTimersByTime(3000);
      p.stop();
      return results.map((r) => r.text);
    };
    expect(run()).toEqual(run());
  });

  it("refuses bad settings", () => {
    expect(() => new LoremProvider({ wordIntervalMs: 0 })).toThrow(RangeError);
    expect(() => new LoremProvider({ minWords: 0 })).toThrow(RangeError);
    expect(() => new LoremProvider({ minWords: 5, maxWords: 4 })).toThrow(RangeError);
  });
});
