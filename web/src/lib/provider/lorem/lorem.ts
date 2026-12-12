// LoremProvider: a stand-in for a streaming speech-to-text provider
// (docs/data-model.md section 3). It ignores the audio and, on a timer, adds
// one word to the current utterance and emits an interim result, until the
// utterance is long enough to emit as final. Timings are settings, so it can
// also drive load tests.

import type { ProviderResult, TranscriptionProvider } from "../types";

export interface LoremOptions {
  /** Time between words. Default 300 ms. */
  wordIntervalMs?: number;
  /** Words per utterance, chosen at random in [minWords, maxWords]. Default 8–20. */
  minWords?: number;
  maxWords?: number;
  /** Returns a number in [0, 1). Default Math.random; set it for repeatable tests. */
  random?: () => number;
}

const WORDS = (
  "lorem ipsum dolor sit amet consectetur adipiscing elit sed do eiusmod tempor " +
  "incididunt ut labore et dolore magna aliqua enim ad minim veniam quis nostrud " +
  "exercitation ullamco laboris nisi aliquip ex ea commodo consequat duis aute irure " +
  "in reprehenderit voluptate velit esse cillum fugiat nulla pariatur excepteur sint " +
  "occaecat cupidatat non proident sunt culpa qui officia deserunt mollit anim id est laborum"
).split(" ");

export class LoremProvider implements TranscriptionProvider {
  onResult: (r: ProviderResult) => void = () => {};

  readonly #interval: number;
  readonly #min: number;
  readonly #max: number;
  readonly #random: () => number;

  #timer: ReturnType<typeof setInterval> | null = null;
  #elapsedMs = 0;
  #words: string[] = [];
  #target = 0;
  #startMs = 0;

  constructor(opts: LoremOptions = {}) {
    this.#interval = opts.wordIntervalMs ?? 300;
    this.#min = opts.minWords ?? 8;
    this.#max = opts.maxWords ?? 20;
    this.#random = opts.random ?? Math.random;
    if (!(this.#interval > 0)) throw new RangeError("wordIntervalMs must be positive");
    if (!(Number.isInteger(this.#min) && this.#min >= 1 && this.#max >= this.#min)) {
      throw new RangeError("need 1 <= minWords <= maxWords");
    }
  }

  start(_audio: MediaStream | null, _language: string): void {
    if (this.#timer !== null) return;
    this.#timer = setInterval(() => this.#tick(), this.#interval);
  }

  /** Stops, emitting any utterance in progress as final, as real providers do. */
  stop(): void {
    if (this.#timer === null) return;
    clearInterval(this.#timer);
    this.#timer = null;
    if (this.#words.length > 0) this.#emit(true);
  }

  #tick(): void {
    this.#elapsedMs += this.#interval;
    if (this.#words.length === 0) {
      this.#startMs = this.#elapsedMs - this.#interval;
      this.#target = this.#min + Math.floor(this.#random() * (this.#max - this.#min + 1));
    }
    const word = WORDS[Math.floor(this.#random() * WORDS.length)] ?? "lorem";
    this.#words.push(word);
    this.#emit(this.#words.length >= this.#target);
  }

  #emit(final: boolean): void {
    const text = this.#words.join(" ");
    const result: ProviderResult = {
      text: text.charAt(0).toUpperCase() + text.slice(1) + (final ? "." : ""),
      final,
      startMs: this.#startMs,
      endMs: this.#elapsedMs,
    };
    if (final) this.#words = [];
    this.onResult(result);
  }
}
