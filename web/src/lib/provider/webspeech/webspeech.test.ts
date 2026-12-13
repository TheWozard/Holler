import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ProviderResult } from "../types";
import {
  WebSpeechProvider,
  type SpeechRecognitionLike,
  type SpeechResultEventLike,
} from "./webspeech";

/** A recognizer the test drives: each run is one instance, as in browsers. */
class FakeRecognition implements SpeechRecognitionLike {
  lang = "";
  continuous = false;
  interimResults = false;
  onresult: SpeechRecognitionLike["onresult"] = null;
  onerror: SpeechRecognitionLike["onerror"] = null;
  onend: SpeechRecognitionLike["onend"] = null;
  started = false;
  aborted = false;
  #results: { isFinal: boolean; text: string }[] = [];

  start(): void {
    this.started = true;
  }
  abort(): void {
    this.aborted = true;
    this.onend?.();
  }

  /** Replaces the results from index `from` on, as browsers do, and fires an event. */
  hear(from: number, ...results: [text: string, final?: boolean][]): void {
    this.#results.splice(from, Infinity, ...results.map(([text, isFinal = false]) => ({ text, isFinal })));
    const list = this.#results.map((r) => Object.assign([{ transcript: r.text }], { isFinal: r.isFinal }));
    this.onresult?.({ results: list } as SpeechResultEventLike);
  }
  fail(error: string): void {
    this.onerror?.({ error });
    this.onend?.();
  }
  end(): void {
    this.onend?.();
  }
}

describe("WebSpeechProvider", () => {
  let runs: FakeRecognition[];
  let results: ProviderResult[];
  let errors: string[];
  let clock: number;

  beforeEach(() => {
    vi.useFakeTimers();
    runs = [];
    results = [];
    errors = [];
    clock = 10_000;
  });
  afterEach(() => vi.useRealTimers());

  const make = () => {
    const p = new WebSpeechProvider({
      create: () => {
        const r = new FakeRecognition();
        runs.push(r);
        return r;
      },
      now: () => clock,
    });
    p.onResult = (r) => results.push(r);
    p.onError = (m) => errors.push(m);
    return p;
  };
  const run = () => runs[runs.length - 1]!;
  const brief = (r: ProviderResult) => [r.text, r.final];

  it("starts continuous recognition with interim results in the session's language", () => {
    make().start(null, "fr-FR");
    expect(run()).toMatchObject({ lang: "fr-FR", continuous: true, interimResults: true, started: true });
  });

  it("emits interim results for the utterance in progress, then the final", () => {
    make().start(null, "en-US");
    run().hear(0, ["hello"]);
    run().hear(0, ["hello there"]);
    run().hear(0, ["Hello there.", true]);
    run().hear(1, [" how are"]);
    expect(results.map(brief)).toEqual([
      ["hello", false],
      ["hello there", false],
      ["Hello there.", true],
      ["how are", false],
    ]);
  });

  it("joins several interim results into one utterance", () => {
    make().start(null, "en-US");
    run().hear(0, ["good"], [" morning"]);
    expect(results.map(brief)).toEqual([["good morning", false]]);
  });

  it("emits each final only once, even when later events repeat it", () => {
    make().start(null, "en-US");
    run().hear(0, ["one", true]);
    run().hear(1, ["two"]);
    run().hear(1, ["two", true]);
    expect(results.filter((r) => r.final).map((r) => r.text)).toEqual(["one", "two"]);
  });

  it("reports times from the first start, with the utterance's start kept", () => {
    make().start(null, "en-US");
    clock += 500;
    run().hear(0, ["a"]);
    clock += 700;
    run().hear(0, ["a b", true]);
    expect(results.map((r) => [r.startMs, r.endMs])).toEqual([
      [500, 500],
      [500, 1200],
    ]);
  });

  it("starts a new run when the browser ends one, closing the open utterance", () => {
    make().start(null, "en-US");
    clock += 5_000;
    run().hear(0, ["cut off"]);
    run().end();
    expect(results.map(brief)).toEqual([
      ["cut off", false],
      ["cut off", true],
    ]);
    vi.advanceTimersByTime(0);
    expect(runs).toHaveLength(2);
    run().hear(0, ["next"]);
    expect(results.at(-1)).toMatchObject({ text: "next", final: false });
  });

  it("stop emits the utterance in progress as final and ignores later events", () => {
    const p = make();
    p.start(null, "en-US");
    const first = run();
    first.hear(0, ["almost done"]);
    p.stop();
    expect(first.aborted).toBe(true);
    expect(results.at(-1)).toMatchObject({ text: "almost done", final: true });
    first.hear(0, ["late", true]);
    vi.runAllTimers();
    expect(results).toHaveLength(2);
    expect(runs).toHaveLength(1);
  });

  it("can be started again after stop", () => {
    const p = make();
    p.start(null, "en-US");
    p.stop();
    p.start(null, "en-US");
    expect(runs).toHaveLength(2);
    expect(run().started).toBe(true);
  });

  it.each([
    ["not-allowed", /microphone/],
    ["service-not-allowed", /isn't allowed/],
    ["audio-capture", /No microphone/],
    ["language-not-supported", /en-US/],
  ])("stops and reports %s without restarting", (code, message) => {
    make().start(null, "en-US");
    run().hear(0, ["said"]);
    run().fail(code);
    vi.runAllTimers();
    expect(errors).toHaveLength(1);
    expect(errors[0]).toMatch(message);
    expect(runs).toHaveLength(1);
    expect(results.at(-1)).toMatchObject({ text: "said", final: true });
  });

  it("restarts after errors that end a run, such as no-speech", () => {
    make().start(null, "en-US");
    clock += 8_000;
    run().fail("no-speech");
    vi.advanceTimersByTime(0);
    expect(runs).toHaveLength(2);
    expect(errors).toEqual([]);
  });

  it("backs off when runs stop at once, and gives up after six in a row", () => {
    make().start(null, "en-US");
    const delays = [250, 500, 1000, 2000, 4000];
    for (const delay of delays) {
      run().fail("network");
      vi.advanceTimersByTime(delay - 1);
      const before = runs.length;
      vi.advanceTimersByTime(1);
      expect(runs.length).toBe(before + 1);
    }
    run().fail("network");
    vi.runAllTimers();
    expect(runs).toHaveLength(6);
    expect(errors).toHaveLength(1);
    expect(errors[0]).toMatch(/speech service isn't responding.*Chrome or Safari/);
  });

  it("gives a general message when runs keep stopping for other reasons", () => {
    make().start(null, "en-US");
    for (let i = 0; i < 6; i++) {
      run().end();
      vi.runAllTimers();
    }
    expect(errors).toEqual(["Speech recognition keeps stopping. Try again."]);
  });

  it("a run that heard something resets the count of quick stops", () => {
    make().start(null, "en-US");
    for (let i = 0; i < 5; i++) {
      run().fail("network");
      vi.runAllTimers();
    }
    run().hear(0, ["back"]);
    run().end();
    vi.advanceTimersByTime(0);
    run().fail("network");
    vi.runAllTimers();
    expect(errors).toEqual([]);
  });

  it("reports a browser without speech recognition", () => {
    const p = new WebSpeechProvider({
      create: () => {
        throw new Error("none");
      },
    });
    p.onError = (m) => errors.push(m);
    p.start(null, "en-US");
    expect(errors).toEqual(["Your browser doesn't support speech recognition."]);
  });
});
