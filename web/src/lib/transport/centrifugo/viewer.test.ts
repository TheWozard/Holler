// Checks what the viewer adapter says to Centrifugo, using a fake WebSocket
// that speaks Centrifugo's JSON protocol. The same adapter runs against real
// Centrifugo in centrifugo.compose.test.ts.

import { afterEach, describe, expect, it, vi } from "vitest";
import { TransportError, type ConnectionState } from "../../protocol";
import { CentrifugoViewerTransport } from "./viewer";

const ID = "q8Zr3vKfT0aW1nYbLx5uHg";

type Cmd = { id: number } & Record<string, Record<string, unknown> | number>;

interface Pub {
  data: unknown;
  offset: number;
}

/** A fake Centrifugo server: decides how to answer each subscribe. */
interface FakeServer {
  sockets: FakeSocket[];
  subscribes: Record<string, unknown>[];
  onSubscribe: (channel: string, req: Record<string, unknown>) => Record<string, unknown>;
}

class FakeSocket {
  onopen: (() => void) | null = null;
  onclose: ((e: { code: number; reason: string }) => void) | null = null;
  onerror: ((e: unknown) => void) | null = null;
  onmessage: ((e: { data: string }) => void) | null = null;
  readyState = 0;
  closed = false;

  constructor(
    readonly url: string,
    readonly server: FakeServer,
  ) {
    server.sockets.push(this);
    setTimeout(() => {
      if (this.closed) return;
      this.readyState = 1;
      this.onopen?.();
    }, 0);
  }

  send(data: string): void {
    for (const line of data.split("\n").filter(Boolean)) {
      const cmd = JSON.parse(line) as Cmd;
      if (cmd.connect) {
        this.#reply({ id: cmd.id, connect: { client: "c1", version: "6.10.5" } });
      } else if (cmd.subscribe) {
        const req = cmd.subscribe as Record<string, unknown>;
        this.server.subscribes.push(req);
        const result = this.server.onSubscribe(req.channel as string, req);
        this.#reply("error" in result ? { id: cmd.id, ...result } : { id: cmd.id, subscribe: result });
      } else {
        this.#reply({ id: cmd.id, ...(cmd.unsubscribe ? { unsubscribe: {} } : {}) });
      }
    }
  }

  push(channel: string, pub: Pub): void {
    this.#reply({ push: { channel, pub } });
  }

  /** The connection drops, as when the network goes. */
  drop(): void {
    this.close();
  }

  close(): void {
    if (this.closed) return;
    this.closed = true;
    this.readyState = 3;
    setTimeout(() => this.onclose?.({ code: 1006, reason: "" }), 0);
  }

  #reply(msg: unknown): void {
    setTimeout(() => {
      if (!this.closed) this.onmessage?.({ data: JSON.stringify(msg) });
    }, 0);
  }
}

function setup(onSubscribe: FakeServer["onSubscribe"] = () => ({ recoverable: true, epoch: "e1", offset: 0 })) {
  const server: FakeServer = { sockets: [], subscribes: [], onSubscribe };
  const websocket = function (url: string) {
    return new FakeSocket(url, server);
  } as unknown as typeof WebSocket;
  const t = new CentrifugoViewerTransport({
    url: "wss://holler.test/connection/websocket",
    websocket,
    minReconnectDelayMs: 10,
    maxReconnectDelayMs: 20,
  });
  const got: unknown[] = [];
  const states: ConnectionState[] = [];
  t.onMessage = (m) => got.push(m);
  t.onConnectionState = (s) => states.push(s);
  return { t, server, got, states };
}

const waitFor = <T>(fn: () => T) => vi.waitFor(fn, { timeout: 2_000, interval: 5 });

describe("CentrifugoViewerTransport", () => {
  const open: CentrifugoViewerTransport[] = [];
  afterEach(async () => {
    await Promise.all(open.splice(0).map((t) => t.leave()));
  });
  const track = <T extends { t: CentrifugoViewerTransport }>(x: T) => (open.push(x.t), x);

  it("subscribes to meta: and seg:, asking to recover from the start (offset 0, no epoch)", async () => {
    const v = track(setup());
    await v.t.join(ID);
    expect(v.server.sockets[0]!.url).toBe("wss://holler.test/connection/websocket");
    expect(v.server.subscribes.map((s) => s.channel).sort()).toEqual([`meta:${ID}`, `seg:${ID}`]);
    for (const s of v.server.subscribes) {
      expect(s.recover).toBe(true);
      expect(s).not.toHaveProperty("offset");
      expect(s).not.toHaveProperty("epoch");
      // No token: viewers are anonymous.
      expect(s).not.toHaveProperty("token");
    }
    expect(v.states).toEqual(["connecting", "connected"]);
  });

  it("passes on the recovered messages, then live ones, in order", async () => {
    const v = track(
      setup((channel) => ({
        recoverable: true,
        epoch: "e1",
        offset: 4,
        publications: [{ data: { n: channel }, offset: 4 }],
      })),
    );
    await v.t.join(ID);
    const sock = v.server.sockets[0]!;
    sock.push(`seg:${ID}`, { data: { n: 5 }, offset: 5 });
    sock.push(`seg:${ID}`, { data: { n: 6 }, offset: 6 });
    await waitFor(() => expect(v.got).toHaveLength(4));
    expect(new Set(v.got.slice(0, 2))).toEqual(
      new Set([{ n: `meta:${ID}` }, { n: `seg:${ID}` }]),
    );
    expect(v.got.slice(2)).toEqual([{ n: 5 }, { n: 6 }]);
  });

  it("reconnects by itself, reports it, and recovers from where it was", async () => {
    let offset = 3;
    const v = track(setup(() => ({ recoverable: true, epoch: "e1", offset })));
    await v.t.join(ID);
    v.server.sockets[0]!.push(`seg:${ID}`, { data: { n: 4 }, offset: 4 });
    await waitFor(() => expect(v.got).toHaveLength(1));

    offset = 4;
    v.server.sockets[0]!.drop();
    await waitFor(() => expect(v.states.at(-1)).toBe("reconnecting"));
    await waitFor(() => expect(v.states.at(-1)).toBe("connected"));
    expect(v.server.sockets).toHaveLength(2);
    expect(v.states).toEqual(["connecting", "connected", "reconnecting", "connected"]);

    const again = v.server.subscribes.slice(2);
    const seg = again.find((s) => s.channel === `seg:${ID}`)!;
    expect(seg).toMatchObject({ recover: true, offset: 4, epoch: "e1" });
    const meta = again.find((s) => s.channel === `meta:${ID}`)!;
    expect(meta).toMatchObject({ recover: true, epoch: "e1" });
  });

  it("rejects join and reports disconnected when Centrifugo refuses the subscribe", async () => {
    const v = setup(() => ({ error: { code: 103, message: "permission denied" } }));
    await expect(v.t.join(ID)).rejects.toSatisfy(
      (e) => e instanceof TransportError && e.kind === "refused",
    );
    expect(v.states.at(-1)).toBe("disconnected");
    await waitFor(() => expect(v.server.sockets.every((s) => s.closed)).toBe(true));
  });

  it("refuses something that isn't a session ID, without connecting", async () => {
    for (const bad of ["", "short", `${ID}x`, "q8Zr3vKfT0aW1nYbLx5u/g", "seg:q8Zr3vKfT0aW1nYbLx"]) {
      const v = setup();
      await expect(v.t.join(bad)).rejects.toBeInstanceOf(TransportError);
      expect(v.server.sockets).toHaveLength(0);
    }
  });

  it("leave closes the connection, stops delivery and reports disconnected", async () => {
    const v = setup();
    await v.t.join(ID);
    const sock = v.server.sockets[0]!;
    await v.t.leave();
    expect(v.states.at(-1)).toBe("disconnected");
    await waitFor(() => expect(sock.closed).toBe(true));
    sock.push(`seg:${ID}`, { data: { n: 1 }, offset: 1 });
    await new Promise((r) => setTimeout(r, 20));
    expect(v.got).toEqual([]);
    expect(v.server.sockets).toHaveLength(1);
  });

  it("leave during join rejects the join", async () => {
    const v = setup();
    const joined = v.t.join(ID);
    await v.t.leave();
    await expect(joined).rejects.toSatisfy(
      (e) => e instanceof TransportError && e.kind === "closed",
    );
  });
});
