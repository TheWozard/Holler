// One contract test suite for every transport pair: the six requirements in
// docs/data-model.md section 5. memory/memory.test.ts runs it against the
// in-memory pair; centrifugo/centrifugo.compose.test.ts runs it against
// holler, two Centrifugo nodes and Redis in Compose (`just test-centrifugo`).
//
// Transports carry WireMessages without reading them, so the messages here
// are well-formed stand-ins (holler checks the shape) that carry a number.

import { afterEach, describe, expect, it, vi } from "vitest";
import { decode, encode } from "../crypto/base64url";
import {
  PROTOCOL_VERSION,
  TransportError,
  type ConnectionState,
  type HostTransport,
  type MessageKind,
  type ViewerTransport,
  type WireMessage,
} from "../protocol";

/** One transport's network: tests cut it to act out a dropped connection. */
export interface Net {
  cut(): void;
  restore(): void;
}

export interface ContractPair<N extends Net> {
  newNet(): N;
  host(net: N): HostTransport;
  viewer(net: N): ViewerTransport;
}

export interface ContractOptions {
  /** How long to wait for something to arrive. */
  timeoutMs: number;
}

export function wire(n: number): WireMessage {
  const ct = new Uint8Array(16);
  new DataView(ct.buffer).setUint32(0, n);
  return { v: PROTOCOL_VERSION, iv: encode(new Uint8Array(12)), ct: encode(ct) };
}

export function numberOf(msg: unknown): number {
  const ct = decode((msg as WireMessage).ct);
  return new DataView(ct.buffer).getUint32(0);
}

export function transportContract<N extends Net>(
  name: string,
  makePair: () => ContractPair<N>,
  opts: ContractOptions,
): void {
  describe(`${name}: transport contract`, () => {
    const cleanup: (() => Promise<void>)[] = [];
    afterEach(async () => {
      await Promise.allSettled(cleanup.splice(0).map((fn) => fn()));
    });

    const waitFor = <T>(fn: () => T) =>
      vi.waitFor(fn, { timeout: opts.timeoutMs, interval: 10 });

    function setup() {
      const pair = makePair();
      const host = (net = pair.newNet()) => {
        const h = pair.host(net);
        const states: ConnectionState[] = [];
        const counts: number[] = [];
        h.onConnectionState = (s) => states.push(s);
        h.onViewerCount = (n) => counts.push(n);
        cleanup.push(() => h.close());
        return { h, net, states, counts };
      };
      const viewer = (net = pair.newNet()) => {
        const v = pair.viewer(net);
        const got: { n: number; msg: unknown }[] = [];
        const states: ConnectionState[] = [];
        v.onMessage = (msg) => got.push({ n: numberOf(msg), msg });
        v.onConnectionState = (s) => states.push(s);
        cleanup.push(() => v.leave());
        const numbers = () => got.map((g) => g.n);
        return { v, net, got, numbers, states };
      };
      return { host, viewer };
    }

    async function publishAll(h: HostTransport, msgs: [MessageKind, number][]) {
      for (const [kind, n] of msgs) await h.publish(kind, wire(n));
    }

    const last = <T>(xs: T[]) => xs[xs.length - 1];

    it("1. only the host publishes to its session", async () => {
      const { host, viewer } = setup();
      const a = host();
      const b = host();
      const id = await a.h.createSession();
      await b.h.createSession();
      const v = viewer();
      await v.v.join(id);

      await b.h.publish("segment", wire(1));
      await b.h.publish("session", wire(2));
      await a.h.publish("segment", wire(3));
      await waitFor(() => expect(v.numbers()).toContain(3));
      expect(v.numbers()).toEqual([3]);
      // A viewer has no way to publish at all.
      expect("publish" in v.v).toBe(false);
    });

    it("2. anyone with the session ID can subscribe, without an account", async () => {
      const { host, viewer } = setup();
      const a = host();
      const id = await a.h.createSession();
      const v = viewer();
      await v.v.join(id);
      await a.h.publish("segment", wire(7));
      await waitFor(() => expect(v.numbers()).toEqual([7]));
      // Exactly what was published: nothing added on the way.
      expect(v.got[0]!.msg).toEqual(wire(7));
    });

    it("3. a new subscriber gets the latest session and segment first, then live", async () => {
      const { host, viewer } = setup();
      const a = host();
      const id = await a.h.createSession();
      await publishAll(a.h, [
        ["session", 1],
        ["segment", 2],
        ["segment", 3],
        ["session", 4],
      ]);

      const v = viewer();
      await v.v.join(id);
      await waitFor(() => expect(v.got).toHaveLength(2));
      expect(new Set(v.numbers())).toEqual(new Set([3, 4]));

      await a.h.publish("segment", wire(5));
      await waitFor(() => expect(v.numbers()).toEqual([expect.any(Number), expect.any(Number), 5]));
    });

    it("3. a subscriber to a session with no messages yet gets only live ones", async () => {
      const { host, viewer } = setup();
      const a = host();
      const id = await a.h.createSession();
      const v = viewer();
      await v.v.join(id);
      await a.h.publish("session", wire(1));
      await waitFor(() => expect(v.numbers()).toEqual([1]));
    });

    it("4. the host learns the viewer count", async () => {
      const { host, viewer } = setup();
      const a = host();
      const id = await a.h.createSession();
      await waitFor(() => expect(last(a.counts)).toBe(0));

      const v1 = viewer();
      await v1.v.join(id);
      await waitFor(() => expect(last(a.counts)).toBe(1));
      const v2 = viewer();
      await v2.v.join(id);
      await waitFor(() => expect(last(a.counts)).toBe(2));
      await v1.v.leave();
      await waitFor(() => expect(last(a.counts)).toBe(1));
    });

    it("5. a viewer reconnects by itself, reports it, and gets the latest message", async () => {
      const { host, viewer } = setup();
      const a = host();
      const id = await a.h.createSession();
      const v = viewer();
      await v.v.join(id);
      expect(v.states).toEqual(["connecting", "connected"]);
      await a.h.publish("segment", wire(1));
      await waitFor(() => expect(v.numbers()).toEqual([1]));

      v.net.cut();
      await waitFor(() => expect(last(v.states)).toBe("reconnecting"));
      // Missed while away: only the latest comes back, as for a new viewer.
      await a.h.publish("segment", wire(2));
      await a.h.publish("segment", wire(3));
      v.net.restore();
      await waitFor(() => expect(last(v.states)).toBe("connected"));
      await waitFor(() => expect(v.numbers()).toEqual([1, 3]));

      await a.h.publish("segment", wire(4));
      await waitFor(() => expect(v.numbers()).toEqual([1, 3, 4]));
      expect(v.states).toEqual(["connecting", "connected", "reconnecting", "connected"]);
    });

    it("5. the host retries failed publishes in order, and reports it", async () => {
      const { host, viewer } = setup();
      const a = host();
      const id = await a.h.createSession();
      const v = viewer();
      await v.v.join(id);

      a.net.cut();
      const sent = [1, 2, 3, 4, 5].map((n) => a.h.publish("segment", wire(n)));
      await waitFor(() => expect(last(a.states)).toBe("reconnecting"));
      a.net.restore();
      await Promise.all(sent);
      await waitFor(() => expect(last(a.states)).toBe("connected"));
      await waitFor(() => expect(v.numbers()).toEqual([1, 2, 3, 4, 5]));
    });

    it("6. messages arrive in the order the host published them", async () => {
      const { host, viewer } = setup();
      const a = host();
      const id = await a.h.createSession();
      const v = viewer();
      await v.v.join(id);

      // Not awaited one by one: the transport keeps the order itself.
      const msgs: [MessageKind, number][] = Array.from({ length: 60 }, (_, i) => [
        i % 10 === 0 ? "session" : "segment",
        i + 1,
      ]);
      await Promise.all(msgs.map(([kind, n]) => a.h.publish(kind, wire(n))));
      await waitFor(() => expect(v.got).toHaveLength(60));
      // Order is promised within each kind; the two kinds are independent.
      for (const kind of ["session", "segment"] as const) {
        const want = msgs.filter(([k]) => k === kind).map(([, n]) => n);
        expect(v.numbers().filter((n) => want.includes(n))).toEqual(want);
      }
    });

    it("close rejects messages still queued and reports disconnected", async () => {
      const { host } = setup();
      const a = host();
      await a.h.createSession();
      a.net.cut();
      const pending = a.h.publish("segment", wire(1));
      await waitFor(() => expect(last(a.states)).toBe("reconnecting"));
      await a.h.close();
      await expect(pending).rejects.toSatisfy(
        (e) => e instanceof TransportError && e.kind === "closed",
      );
      expect(last(a.states)).toBe("disconnected");
      await expect(a.h.publish("segment", wire(2))).rejects.toBeInstanceOf(TransportError);
    });

    it("leave stops delivery and reports disconnected", async () => {
      const { host, viewer } = setup();
      const a = host();
      const id = await a.h.createSession();
      const v = viewer();
      await v.v.join(id);
      await v.v.leave();
      expect(last(v.states)).toBe("disconnected");
      await a.h.publish("segment", wire(1));
      // Give a stray message the chance to arrive.
      const w = viewer();
      await w.v.join(id);
      await waitFor(() => expect(w.numbers()).toEqual([1]));
      expect(v.got).toEqual([]);
    });
  });
}
