import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { readJoinLink } from "../crypto";
import type { ProviderResult, TranscriptionProvider } from "../provider/types";
import { Link, MemoryRelay } from "../transport/memory";
import { ViewerSession } from "../viewer/viewer-session.svelte";
import { HostSession } from "./host-session.svelte";

/** A provider the test drives by hand. */
class ManualProvider implements TranscriptionProvider {
  onResult: (r: ProviderResult) => void = () => {};
  onError?: (message: string) => void;
  running = false;
  starts = 0;
  #text = "";
  start(): void {
    this.running = true;
    this.starts++;
  }
  /** Stops with an error, as when the microphone is blocked. */
  fail(message: string): void {
    this.stop();
    this.onError?.(message);
  }
  stop(): void {
    if (!this.running) return;
    this.running = false;
    if (this.#text) this.say("", true);
  }
  say(words: string, final = false): void {
    this.#text = (this.#text ? `${this.#text} ${words}` : words).trim();
    this.onResult({ text: this.#text, final, startMs: 0, endMs: 1 });
    if (final) this.#text = "";
  }
}

function setup() {
  const relay = new MemoryRelay();
  const provider = new ManualProvider();
  const hostLink = new Link();
  const host = new HostSession({
    transport: relay.host({ link: hostLink, backoff: { minMs: 5, maxMs: 20 } }),
    provider,
    origin: "https://holler.test",
    language: "en-US",
    now: () => 1_000,
  });
  const viewer = () => new ViewerSession(relay.viewer());
  const join = async (v: ViewerSession) => {
    const url = new URL(host.joinUrl!);
    await v.open(url.pathname, url.hash);
    return v;
  };
  return { relay, provider, host, hostLink, viewer, join };
}

const texts = (v: { segments: { text: string }[] }) => v.segments.map((s) => s.text);

describe("HostSession and ViewerSession", () => {
  beforeEach(() => vi.useFakeTimers({ toFake: ["setTimeout", "setInterval", "clearTimeout", "clearInterval"] }));
  afterEach(() => vi.useRealTimers());

  it("start makes a join link with the session ID and key, and sends the session", async () => {
    const s = setup();
    await s.host.start("  Tuesday standup ");
    expect(s.host.status).toBe("live");
    const url = new URL(s.host.joinUrl!);
    expect(url.origin).toBe("https://holler.test");
    expect(url.pathname).toMatch(/^\/j\/[A-Za-z0-9_-]{22}$/);
    expect(url.hash).toMatch(/^#[A-Za-z0-9_-]{43}$/);
    const link = await readJoinLink(url.pathname, url.hash);
    expect(link.status).toBe("ok");

    const v = await s.join(s.viewer());
    await vi.waitFor(() => expect(v.session?.title).toBe("Tuesday standup"));
    expect(v.session).toMatchObject({ language: "en-US", status: "live", createdAt: 1_000 });
    expect(v.phase).toBe("ok");
  });

  it("carries the transcript to viewers, merging interim updates", async () => {
    const s = setup();
    await s.host.start();
    const v = await s.join(s.viewer());
    s.provider.say("hello");
    s.provider.say("there");
    expect(texts(s.host)).toEqual(["hello there"]);
    await vi.advanceTimersByTimeAsync(250);
    await vi.waitFor(() => expect(texts(v)).toEqual(["hello there"]));
    s.provider.say("friend", true);
    await vi.waitFor(() => expect(v.segments).toEqual([expect.objectContaining({ text: "hello there friend", final: true })]));
    s.provider.say("next");
    await vi.advanceTimersByTimeAsync(250);
    await vi.waitFor(() => expect(texts(v)).toEqual(["hello there friend", "next"]));
  });

  it("a viewer joining mid-sentence sees the sentence in progress", async () => {
    const s = setup();
    await s.host.start("Talk");
    const sent = vi.spyOn(s.relay, "publish");
    s.provider.say("first sentence", true);
    s.provider.say("half of the");
    await vi.advanceTimersByTimeAsync(250);
    // Encryption is asynchronous: wait until both segments have gone out.
    await vi.waitFor(() =>
      expect(sent.mock.calls.filter(([, , kind]) => kind === "segment")).toHaveLength(2),
    );
    const v = await s.join(s.viewer());
    await vi.waitFor(() => expect(texts(v)).toEqual(["half of the"]));
    expect(v.session?.title).toBe("Talk");
  });

  it("tracks the viewer count and sends the session again when it changes", async () => {
    const s = setup();
    const sent = vi.spyOn(s.relay, "publish");
    const sessions = () => sent.mock.calls.filter(([, , kind]) => kind === "session").length;
    await s.host.start();
    await vi.waitFor(() => expect(sessions()).toBe(1));
    await s.join(s.viewer());
    await vi.waitFor(() => expect(s.host.viewers).toBe(1));
    await vi.waitFor(() => expect(sessions()).toBe(2));
    await s.join(s.viewer());
    await vi.waitFor(() => expect(s.host.viewers).toBe(2));
    await vi.waitFor(() => expect(sessions()).toBe(3));
  });

  it("end sends what's left, then ended, then closes", async () => {
    const s = setup();
    await s.host.start();
    const v = await s.join(s.viewer());
    s.provider.say("last words");
    await s.host.end();
    expect(s.host.status).toBe("ended");
    expect(s.provider.running).toBe(false);
    await vi.waitFor(() => expect(v.session?.status).toBe("ended"));
    expect(v.segments).toEqual([expect.objectContaining({ text: "last words", final: true })]);
  });

  it("sends the session again periodically, so late viewers get it", async () => {
    const s = setup();
    await s.host.start("Long talk");
    const v = s.viewer();
    const sent = vi.spyOn(s.relay, "publish");
    await vi.advanceTimersByTimeAsync(30 * 60_000);
    expect(sent.mock.calls.filter(([, , kind]) => kind === "session").length).toBeGreaterThanOrEqual(1);
    await s.join(v);
    await vi.waitFor(() => expect(v.session?.title).toBe("Long talk"));
  });

  it("keeps going through a dropped connection", async () => {
    const s = setup();
    await s.host.start();
    const v = await s.join(s.viewer());
    s.hostLink.cut();
    expect(s.host.connection).toBe("reconnecting");
    s.provider.say("during the outage", true);
    await vi.advanceTimersByTimeAsync(100);
    s.hostLink.restore();
    await vi.waitFor(() => expect(texts(v)).toEqual(["during the outage"]));
    expect(s.host.connection).toBe("connected");
    expect(s.host.status).toBe("live");
  });

  it("fails cleanly if the session can't be created", async () => {
    const s = setup();
    s.hostLink.cut();
    await s.host.start();
    expect(s.host.status).toBe("failed");
    expect(s.host.error).toMatch(/try again/);
    expect(s.provider.running).toBe(false);
  });
});

describe("ViewerSession links", () => {
  it.each([
    ["no key", "/j/q8Zr3vKfT0aW1nYbLx5uHg", ""],
    ["empty key", "/j/q8Zr3vKfT0aW1nYbLx5uHg", "#"],
    ["short key", "/j/q8Zr3vKfT0aW1nYbLx5uHg", "#abc"],
    ["bad session ID", "/j/nope", `#${"A".repeat(43)}`],
    ["no session ID", "/j/", `#${"A".repeat(43)}`],
  ])("reports %s as incomplete without connecting", async (_, path, hash) => {
    const relay = new MemoryRelay();
    const t = relay.viewer();
    const join = vi.spyOn(t, "join");
    const v = new ViewerSession(t);
    await v.open(path, hash);
    expect(v.phase).toBe("incomplete");
    expect(join).not.toHaveBeenCalled();
  });

  it("shows a provider error, keeps the session live, and can retry", async () => {
    const s = setup();
    await s.host.start();
    const v = await s.join(s.viewer());
    s.provider.say("before");
    s.provider.fail("Holler can't use the microphone.");
    expect(s.host.providerError).toBe("Holler can't use the microphone.");
    expect(s.host.status).toBe("live");
    await vi.waitFor(() => expect(v.segments.map((x) => [x.text, x.final])).toEqual([["before", true]]));

    s.host.retryProvider();
    expect(s.host.providerError).toBeNull();
    expect(s.provider.starts).toBe(2);
    s.provider.say("after", true);
    await vi.waitFor(() => expect(texts(v)).toEqual(["before", "after"]));
  });

  it("ignores provider errors once the session has ended", async () => {
    const s = setup();
    await s.host.start();
    await s.host.end();
    s.provider.onError?.("late");
    expect(s.host.providerError).toBeNull();
    s.host.retryProvider();
    expect(s.provider.starts).toBe(1);
  });

  it("reports the wrong key as incomplete once a message fails to open", async () => {
    const s = setup();
    await s.host.start("Secret");
    const url = new URL(s.host.joinUrl!);
    const wrong = `#${"A".repeat(43)}`;
    const v = s.viewer();
    await v.open(url.pathname, wrong);
    await vi.waitFor(() => expect(v.phase).toBe("incomplete"));
    expect(v.session).toBeNull();
    expect(v.connection).toBe("disconnected");
  });
});
