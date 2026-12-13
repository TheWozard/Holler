import { describe, expect, it } from "vitest";
import { TransportError } from "../../protocol";
import { transportContract, wire } from "../contract";
import { Link, MemoryRelay } from "./memory";

transportContract(
  "in-memory",
  () => {
    const relay = new MemoryRelay();
    return {
      newNet: () => new Link(),
      host: (link) => relay.host({ link, backoff: { minMs: 5, maxMs: 20 } }),
      viewer: (link) => relay.viewer({ link }),
    };
  },
  { timeoutMs: 1_000 },
);

describe("MemoryRelay", () => {
  it("refuses a publish without the session's secret", async () => {
    const relay = new MemoryRelay();
    const host = relay.host();
    const id = await host.createSession();
    expect(() => relay.publish(id, {}, "segment", wire(1))).toThrow(TransportError);
    expect(() => relay.publish("q8Zr3vKfT0aW1nYbLx5uHg", {}, "segment", wire(1))).toThrow(TransportError);
    await host.close();
  });
});
