import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { TransportError } from "../protocol";
import { PublishQueue, backoffDelay, type Outcome } from "./queue";

describe("backoffDelay", () => {
  const b = { minMs: 100, maxMs: 1_000 };

  it("doubles from minMs up to maxMs, with up to half taken off", () => {
    expect(backoffDelay(0, b, () => 0)).toBe(50);
    expect(backoffDelay(0, b, () => 1)).toBe(100);
    expect(backoffDelay(1, b, () => 1)).toBe(200);
    expect(backoffDelay(3, b, () => 1)).toBe(800);
    expect(backoffDelay(4, b, () => 1)).toBe(1_000);
    expect(backoffDelay(4, b, () => 0)).toBe(500);
    expect(backoffDelay(1_000, b, () => 1)).toBe(1_000);
  });
});

describe("PublishQueue", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  const backoff = { minMs: 100, maxMs: 100 };
  const retry = () => new TransportError("retry", "down");

  /** A send that fails while `down` is set, and records what got through. */
  function harness(fail: (n: number) => TransportError | null = () => null) {
    const sent: number[] = [];
    const outcomes: Outcome[] = [];
    let attempts = 0;
    const q = new PublishQueue<number>(
      async (n) => {
        attempts++;
        const err = fail(n);
        if (err) throw err;
        sent.push(n);
      },
      { backoff, onOutcome: (o) => outcomes.push(o) },
    );
    return { q, sent, outcomes, attempts: () => attempts };
  }

  it("sends one at a time, in order", async () => {
    let inFlight = 0;
    let most = 0;
    const sent: number[] = [];
    const q = new PublishQueue<number>(async (n) => {
      most = Math.max(most, ++inFlight);
      await new Promise((r) => setTimeout(r, 10 - n));
      sent.push(n);
      inFlight--;
    });
    const all = Promise.all([1, 2, 3, 4, 5].map((n) => q.push(n)));
    await vi.runAllTimersAsync();
    await all;
    expect(sent).toEqual([1, 2, 3, 4, 5]);
    expect(most).toBe(1);
  });

  it("retries a failed message before any later one, then resumes", async () => {
    let down = true;
    const h = harness(() => (down ? retry() : null));
    const all = Promise.all([1, 2, 3].map((n) => h.q.push(n)));
    await vi.advanceTimersByTimeAsync(350);
    expect(h.sent).toEqual([]);
    expect(h.q.retrying).toBe(true);
    expect(h.attempts()).toBeGreaterThan(2);
    down = false;
    await vi.runAllTimersAsync();
    await all;
    expect(h.sent).toEqual([1, 2, 3]);
    expect(h.q.retrying).toBe(false);
    expect(h.outcomes[0]).toBe("retry");
    expect(h.outcomes.slice(-3)).toEqual(["ok", "ok", "ok"]);
  });

  it("treats errors that aren't TransportErrors as temporary", async () => {
    let down = true;
    const sent: number[] = [];
    const q = new PublishQueue<number>(
      async (n) => {
        if (down) throw new TypeError("fetch failed");
        sent.push(n);
      },
      { backoff },
    );
    const p = q.push(1);
    await vi.advanceTimersByTimeAsync(150);
    down = false;
    await vi.runAllTimersAsync();
    await p;
    expect(sent).toEqual([1]);
  });

  it("rejects a refused message and goes on with the next", async () => {
    const h = harness((n) => (n === 2 ? new TransportError("refused", "bad") : null));
    const results = await Promise.allSettled([1, 2, 3].map((n) => h.q.push(n)));
    expect(results.map((r) => r.status)).toEqual(["fulfilled", "rejected", "fulfilled"]);
    expect(h.sent).toEqual([1, 3]);
  });

  it("stops at a fatal error and rejects everything after it", async () => {
    const fatal = new TransportError("fatal", "signed out");
    const h = harness((n) => (n === 2 ? fatal : null));
    const results = await Promise.allSettled([1, 2, 3].map((n) => h.q.push(n)));
    expect(results.map((r) => r.status)).toEqual(["fulfilled", "rejected", "rejected"]);
    expect(results[2]).toEqual({ status: "rejected", reason: fatal });
    expect(h.sent).toEqual([1]);
    expect(h.outcomes).toContain("fatal");
    await expect(h.q.push(4)).rejects.toBe(fatal);
  });

  it("close rejects queued messages, even one waiting to retry", async () => {
    const h = harness(() => retry());
    const a = h.q.push(1);
    const b = h.q.push(2);
    await vi.advanceTimersByTimeAsync(50);
    h.q.close();
    for (const p of [a, b]) {
      await expect(p).rejects.toSatisfy((e) => e instanceof TransportError && e.kind === "closed");
    }
    const tries = h.attempts();
    await vi.runAllTimersAsync();
    expect(h.attempts()).toBe(tries);
    await expect(h.q.push(3)).rejects.toBeInstanceOf(TransportError);
  });

  it("wake retries at once instead of waiting out the backoff", async () => {
    let down = true;
    const h = harness(() => (down ? retry() : null));
    const p = h.q.push(1);
    await vi.advanceTimersByTimeAsync(0);
    expect(h.attempts()).toBe(1);
    down = false;
    h.q.wake();
    await p;
    expect(h.sent).toEqual([1]);
  });
});
