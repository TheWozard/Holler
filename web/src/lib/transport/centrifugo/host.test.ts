import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { TransportError, type ConnectionState, type WireMessage } from "../../protocol";
import { CentrifugoHostTransport } from "./host";

const SESSION_ID = "q8Zr3vKfT0aW1nYbLx5uHg";
const SECRET = "very-secret-host-secret";
const MSG: WireMessage = { v: 1, iv: "AAAAAAAAAAAAAAAA", ct: "AAAAAAAAAAAAAAAAAAAAAA" };

interface Call {
  url: string;
  init: RequestInit;
  body: unknown;
}

/** A fake holler. `reply` decides each answer; every request is recorded. */
function fakeHoller(reply: (url: string, body: unknown) => Response | Error) {
  const calls: Call[] = [];
  const fetch = vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
    const url = String(input);
    const body = typeof init.body === "string" ? (JSON.parse(init.body) as unknown) : undefined;
    calls.push({ url, init, body });
    const r = reply(url, body);
    if (r instanceof Error) throw r;
    return r;
  });
  return { fetch: fetch as unknown as typeof globalThis.fetch, calls };
}

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
const created = () => json(201, { sessionId: SESSION_ID, hostSecret: SECRET });
const noContent = () => new Response(null, { status: 204 });

/** Answers holler's three endpoints; `messages` and `viewers` can be swapped. */
function routes(over: { messages?: () => Response | Error; viewers?: () => Response | Error } = {}) {
  return (url: string): Response | Error => {
    if (url.endsWith("/api/sessions")) return created();
    if (url.endsWith("/messages")) return (over.messages ?? noContent)();
    if (url.endsWith("/viewers")) return (over.viewers ?? (() => json(200, { viewers: 0 })))();
    return new Response(null, { status: 404 });
  };
}

function make(reply: (url: string, body: unknown) => Response | Error) {
  const holler = fakeHoller(reply);
  const t = new CentrifugoHostTransport({
    baseUrl: "https://holler.test",
    fetch: holler.fetch,
    viewerPollMs: 1_000,
    backoff: { minMs: 100, maxMs: 100 },
  });
  const states: ConnectionState[] = [];
  const counts: number[] = [];
  t.onConnectionState = (s) => states.push(s);
  t.onViewerCount = (n) => counts.push(n);
  return { t, ...holler, states, counts };
}

describe("CentrifugoHostTransport", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("creates the session with a bare POST and keeps the secret to itself", async () => {
    const h = make(routes());
    expect(await h.t.createSession()).toBe(SESSION_ID);
    const c = h.calls[0]!;
    expect(c.url).toBe("https://holler.test/api/sessions");
    expect(c.init.method).toBe("POST");
    expect(c.init.body).toBeUndefined();
    expect(c.init.credentials).toBe("same-origin");
    expect(c.init.redirect).toBe("error");
    expect(h.states).toEqual(["connecting", "connected"]);
    await h.t.close();
  });

  it("posts each message to holler with the secret, on the channel for its kind", async () => {
    const h = make(routes());
    await h.t.createSession();
    await h.t.publish("session", MSG);
    await h.t.publish("segment", { ...MSG, extra: "dropped" } as WireMessage);
    const posts = h.calls.filter((c) => c.url.endsWith("/messages"));
    expect(posts.map((c) => c.url)).toEqual([
      `https://holler.test/api/sessions/${SESSION_ID}/messages`,
      `https://holler.test/api/sessions/${SESSION_ID}/messages`,
    ]);
    expect(posts.map((c) => c.body)).toEqual([
      { hostSecret: SECRET, channel: "meta", message: MSG },
      { hostSecret: SECRET, channel: "seg", message: MSG },
    ]);
    expect(new Headers(posts[0]!.init.headers).get("Content-Type")).toBe("application/json");
    await h.t.close();
  });

  it("retries a publish holler couldn't pass on, and reports reconnecting", async () => {
    let failures = 3;
    const h = make(
      routes({
        messages: () => (failures-- > 0 ? json(502, { error: "relay unavailable" }) : noContent()),
      }),
    );
    await h.t.createSession();
    const p = h.t.publish("segment", MSG);
    await vi.advanceTimersByTimeAsync(0);
    expect(h.states.at(-1)).toBe("reconnecting");
    await vi.advanceTimersByTimeAsync(500);
    await p;
    expect(h.states.at(-1)).toBe("connected");
    expect(h.calls.filter((c) => c.url.endsWith("/messages"))).toHaveLength(4);
    await h.t.close();
  });

  it("retries network errors and timeouts", async () => {
    let failures = 2;
    const h = make(
      routes({ messages: () => (failures-- > 0 ? new TypeError("fetch failed") : noContent()) }),
    );
    await h.t.createSession();
    const p = h.t.publish("segment", MSG);
    await vi.advanceTimersByTimeAsync(500);
    await p;
    await h.t.close();
  });

  it.each([400, 413])("drops a message holler refuses (%i) and sends the next", async (status) => {
    let first = true;
    const h = make(
      routes({
        messages: () => {
          const r = first ? json(status, { error: "bad message" }) : noContent();
          first = false;
          return r;
        },
      }),
    );
    await h.t.createSession();
    const a = h.t.publish("segment", MSG);
    const b = h.t.publish("segment", MSG);
    await expect(a).rejects.toSatisfy((e) => e instanceof TransportError && e.kind === "refused");
    await b;
    expect(h.states.at(-1)).toBe("connected");
    await h.t.close();
  });

  it.each([401, 403])("stops when holler refuses the host (%i)", async (status) => {
    const h = make(routes({ messages: () => json(status, { error: "no" }) }));
    await h.t.createSession();
    const a = h.t.publish("segment", MSG);
    const b = h.t.publish("segment", MSG);
    await expect(a).rejects.toSatisfy((e) => e instanceof TransportError && e.kind === "fatal");
    await expect(b).rejects.toBeInstanceOf(TransportError);
    expect(h.states.at(-1)).toBe("disconnected");
    // Polling stops too.
    const n = h.calls.length;
    await vi.advanceTimersByTimeAsync(5_000);
    expect(h.calls).toHaveLength(n);
  });

  it("rejects queued messages with the refusal when the viewer count is refused", async () => {
    const h = make(
      routes({ messages: () => json(502, {}), viewers: () => json(403, { error: "no" }) }),
    );
    await h.t.createSession();
    const p = h.t.publish("segment", MSG).catch((e: unknown) => e);
    await vi.advanceTimersByTimeAsync(0);
    expect(await p).toSatisfy((e) => e instanceof TransportError && e.kind === "fatal");
    expect(h.states.at(-1)).toBe("disconnected");
  });

  it("polls the viewer count and reports only changes", async () => {
    const answers = [0, 0, 2, 2, 1];
    const h = make(routes({ viewers: () => json(200, { viewers: answers.shift() ?? 1 }) }));
    await h.t.createSession();
    await vi.advanceTimersByTimeAsync(4_500);
    expect(h.counts).toEqual([0, 2, 1]);
    const polls = h.calls.filter((c) => c.url.endsWith("/viewers"));
    expect(polls[0]!.url).toBe(`https://holler.test/api/sessions/${SESSION_ID}/viewers`);
    expect(polls[0]!.body).toEqual({ hostSecret: SECRET });
    await h.t.close();
  });

  it("reports reconnecting while the viewer count can't be read, and recovers", async () => {
    let down = false;
    const h = make(routes({ viewers: () => (down ? json(502, {}) : json(200, { viewers: 0 })) }));
    await h.t.createSession();
    await vi.advanceTimersByTimeAsync(0);
    down = true;
    await vi.advanceTimersByTimeAsync(1_000);
    expect(h.states.at(-1)).toBe("reconnecting");
    down = false;
    await vi.advanceTimersByTimeAsync(1_000);
    expect(h.states).toEqual(["connecting", "connected", "reconnecting", "connected"]);
    await h.t.close();
  });

  it("stops polling once closed", async () => {
    const h = make(routes());
    await h.t.createSession();
    await h.t.close();
    const n = h.calls.length;
    await vi.advanceTimersByTimeAsync(10_000);
    expect(h.calls).toHaveLength(n);
    expect(h.states.at(-1)).toBe("disconnected");
  });

  it("fails createSession on a bad reply or refusal, without retrying", async () => {
    for (const reply of [
      () => json(401, { error: "sign in first" }),
      () => json(201, { sessionId: "short", hostSecret: SECRET }),
      () => json(201, { sessionId: SESSION_ID }),
      () => new Response("not json", { status: 201 }),
      () => new TypeError("fetch failed"),
    ]) {
      const h = make(reply);
      await expect(h.t.createSession()).rejects.toBeInstanceOf(TransportError);
      expect(h.calls).toHaveLength(1);
      expect(h.states).toEqual(["connecting", "disconnected"]);
    }
  });

  it("never puts the host secret in an error", async () => {
    const errors: unknown[] = [];
    for (const status of [400, 403, 502]) {
      const h = make(routes({ messages: () => json(status, { error: SECRET }) }));
      await h.t.createSession();
      const p = h.t.publish("segment", MSG).catch((e: unknown) => errors.push(e));
      await vi.advanceTimersByTimeAsync(0);
      await h.t.close();
      await p;
    }
    expect(errors).toHaveLength(3);
    for (const e of errors) {
      expect(String(e)).not.toContain(SECRET);
      expect(JSON.stringify(e)).not.toContain(SECRET);
    }
  });

  it("refuses to publish before the session exists", async () => {
    const h = make(routes());
    await expect(h.t.publish("segment", MSG)).rejects.toThrow();
    expect(h.calls).toHaveLength(0);
  });
});
