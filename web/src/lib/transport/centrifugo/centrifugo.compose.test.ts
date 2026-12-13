// The transport contract against the real Centrifugo adapters: the host
// signed in to holler, viewers on Centrifugo, two copies of each, Redis
// between them. Run with `just test-centrifugo`.
//
// Hosts and viewers are spread over the copies, so most tests also cross
// from one copy to the other. A test "cuts" a transport's network by failing
// its requests and closing its WebSockets, which drives the adapters' own
// retry and reconnect code against the real services.

import { describe, expect, inject, it } from "vitest";
import { transportContract, wire, type Net } from "../contract";
import { CentrifugoHostTransport } from "./host";
import { CentrifugoViewerTransport } from "./viewer";

const env = inject("compose");
const origin = new URL(env.publicUrl).origin;

/** fetch as a signed-in host's browser on Holler's page would send it. */
function hostFetch(cookie: string | null): typeof fetch {
  return (input, init) => {
    const headers = new Headers(init?.headers);
    headers.set("Origin", origin);
    if (cookie) headers.set("Cookie", cookie);
    return fetch(input, { ...init, headers });
  };
}

class FlakyNet implements Net {
  #down = false;
  readonly #sockets = new Set<WebSocket>();
  readonly fetch: typeof fetch;
  readonly WebSocket: typeof WebSocket;

  constructor(base: typeof fetch) {
    this.fetch = (input, init) =>
      this.#down ? Promise.reject(new TypeError("network down")) : base(input, init);
    const net = this;
    this.WebSocket = class extends WebSocket {
      constructor(url: string | URL, protocols?: string | string[]) {
        super(url, protocols);
        net.#sockets.add(this);
        this.addEventListener("close", () => net.#sockets.delete(this));
        if (net.#down) this.close();
      }
    };
  }

  cut(): void {
    this.#down = true;
    for (const s of this.#sockets) s.close();
  }

  restore(): void {
    this.#down = false;
  }
}

let n = 0;
const pick = <T>(xs: T[]) => xs[n++ % xs.length]!;

transportContract(
  "centrifugo (compose)",
  () => ({
    newNet: () => new FlakyNet(hostFetch(env.loginCookie)),
    host: (net) =>
      new CentrifugoHostTransport({
        baseUrl: pick(env.hollerUrls),
        fetch: net.fetch,
        viewerPollMs: 200,
        backoff: { minMs: 100, maxMs: 1_000 },
      }),
    viewer: (net) =>
      new CentrifugoViewerTransport({
        url: pick(env.centrifugoUrls),
        websocket: net.WebSocket,
        minReconnectDelayMs: 100,
        maxReconnectDelayMs: 1_000,
      }),
  }),
  { timeoutMs: 10_000 },
);

describe("centrifugo (compose): refusals", () => {
  it("holler refuses a host that isn't signed in", async () => {
    const h = new CentrifugoHostTransport({
      baseUrl: env.hollerUrls[0]!,
      fetch: hostFetch(null),
    });
    await expect(h.createSession()).rejects.toMatchObject({ kind: "fatal" });
  });

  it("holler refuses a signed-in host publishing to a session it didn't create", async () => {
    const owner = new CentrifugoHostTransport({
      baseUrl: env.hollerUrls[0]!,
      fetch: hostFetch(env.loginCookie),
    });
    const id = await owner.createSession();
    const viewer = new CentrifugoViewerTransport({ url: env.centrifugoUrls[1]! });
    const got: unknown[] = [];
    viewer.onMessage = (m) => got.push(m);
    await viewer.join(id);

    // The same user, with a real secret for their own other session, sends
    // it to this session's URL instead.
    let swap: [string, string] | null = null;
    const thief = new CentrifugoHostTransport({
      baseUrl: env.hollerUrls[1]!,
      viewerPollMs: 60_000,
      fetch: (input, init) => {
        const url = swap ? String(input).replace(...swap) : String(input);
        return hostFetch(env.loginCookie)(url, init);
      },
    });
    const thiefId = await thief.createSession();
    swap = [thiefId, id];
    await expect(thief.publish("segment", wire(1))).rejects.toMatchObject({ kind: "fatal" });

    await owner.publish("segment", wire(2));
    await expect.poll(() => got.length, { timeout: 5_000 }).toBe(1);
    expect(got).toEqual([wire(2)]);
    await Promise.all([owner.close(), thief.close(), viewer.leave()]);
  });
});
