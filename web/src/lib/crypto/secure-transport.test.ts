import { afterEach, describe, expect, it, vi } from "vitest";
import type { HostMessage, SegmentMessage } from "../protocol";
import { MemoryRelay } from "../transport/memory";
import { SecureHost, SecureViewer } from "./secure-transport";
import { generateSessionKey, type OpenResult } from "./session-key";

const segment = (id: number, text: string): SegmentMessage => ({
  type: "segment",
  segment: { id, text, final: true, startMs: 0, endMs: 1, rev: 0 },
});

async function setup() {
  const relay = new MemoryRelay();
  const host = relay.host();
  const sessionId = await host.createSession();
  const { key } = await generateSessionKey();
  const viewer = relay.viewer();
  const results: OpenResult[] = [];
  const carried: unknown[] = [];
  const secureViewer = new SecureViewer(viewer, key, sessionId);
  secureViewer.onResult = (r) => results.push(r);
  // Record what the transport delivers, as well as passing it on.
  const open = viewer.onMessage;
  viewer.onMessage = (m) => {
    carried.push(m);
    open(m);
  };
  await viewer.join(sessionId);
  return { relay, host, viewer, sessionId, key, secure: new SecureHost(host, key, sessionId), results, carried };
}

describe("SecureHost and SecureViewer", () => {
  afterEach(() => vi.restoreAllMocks());

  it("carry messages end to end, encrypted on the way", async () => {
    const s = await setup();
    const msg: HostMessage = segment(0, "the secret plan");
    await s.secure.send(msg);
    await vi.waitFor(() => expect(s.results).toHaveLength(1));
    expect(s.results[0]).toEqual({ status: "ok", message: msg });
    const onTheWire = JSON.stringify(s.carried);
    expect(onTheWire).not.toContain("secret plan");
    expect(onTheWire).not.toContain('"segment"');
  });

  it("keep the order even when encryption finishes out of order", async () => {
    const s = await setup();
    // Make each encryption slower than the one after it.
    const real = crypto.subtle.encrypt.bind(crypto.subtle);
    let delay = 50;
    vi.spyOn(crypto.subtle, "encrypt").mockImplementation(async (...args) => {
      const d = (delay -= 5);
      await new Promise((r) => setTimeout(r, d));
      return real(...args);
    });
    await Promise.all(Array.from({ length: 8 }, (_, i) => s.secure.send(segment(i, `s${i}`))));
    await vi.waitFor(() => expect(s.results).toHaveLength(8));
    const ids = s.results.map((r) => (r.status === "ok" && r.message.type === "segment" ? r.message.segment.id : -1));
    expect(ids).toEqual([0, 1, 2, 3, 4, 5, 6, 7]);
  });

  it("keep the order when decryption finishes out of order", async () => {
    const s = await setup();
    const real = crypto.subtle.decrypt.bind(crypto.subtle);
    let delay = 50;
    vi.spyOn(crypto.subtle, "decrypt").mockImplementation(async (...args) => {
      const d = (delay -= 5);
      await new Promise((r) => setTimeout(r, d));
      return real(...args);
    });
    for (let i = 0; i < 8; i++) await s.secure.send(segment(i, `s${i}`));
    await vi.waitFor(() => expect(s.results).toHaveLength(8), { timeout: 2_000 });
    const ids = s.results.map((r) => (r.status === "ok" && r.message.type === "segment" ? r.message.segment.id : -1));
    expect(ids).toEqual([0, 1, 2, 3, 4, 5, 6, 7]);
  });

  it("report a message under the wrong key as undecryptable", async () => {
    const s = await setup();
    const { key: other } = await generateSessionKey();
    await new SecureHost(s.host, other, s.sessionId).send(segment(0, "x"));
    await vi.waitFor(() => expect(s.results).toEqual([{ status: "undecryptable" }]));
  });

  it("keep going after a handler throws", async () => {
    const s = await setup();
    const reported = vi.fn();
    vi.stubGlobal("reportError", reported);
    let first = true;
    const seen: OpenResult[] = [];
    const v = new SecureViewer(s.viewer, s.key, s.sessionId);
    v.onResult = (r) => {
      seen.push(r);
      if (first) {
        first = false;
        throw new Error("handler bug");
      }
    };
    await s.secure.send(segment(0, "a"));
    await s.secure.send(segment(1, "b"));
    await vi.waitFor(() => expect(seen).toHaveLength(2));
    expect(reported).toHaveBeenCalledTimes(1);
    vi.unstubAllGlobals();
  });

  it("reject send when the transport refuses, and keep sending after", async () => {
    const s = await setup();
    const spy = vi.spyOn(s.host, "publish");
    spy.mockRejectedValueOnce(new Error("refused"));
    await expect(s.secure.send(segment(0, "a"))).rejects.toThrow("refused");
    spy.mockRestore();
    await s.secure.send(segment(1, "b"));
    await vi.waitFor(() => expect(s.results).toHaveLength(1));
  });
});
