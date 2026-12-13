// WebSpeechProvider: speech to text with the browser's own speech recognition
// (the Web Speech API), on the host's device. Free and needs no server, but
// the browser decides who hears the audio: Chrome sends it to Google's speech
// service, Safari to Apple's. Firefox doesn't support it.
//
// Browsers end a recognition run by themselves after a silence or a while,
// so the provider starts a new one until it's stopped. A run that stops at
// once, again and again (no network, say), is reported as an error.

import type { ProviderResult, TranscriptionProvider } from "../types";

// The part of the Web Speech API used here. TypeScript's DOM types don't
// include it.
interface SpeechAlternativeLike {
  transcript: string;
}
interface SpeechResultLike {
  readonly isFinal: boolean;
  readonly length: number;
  readonly [index: number]: SpeechAlternativeLike | undefined;
}
export interface SpeechResultEventLike {
  readonly results: { readonly length: number; readonly [index: number]: SpeechResultLike | undefined };
}
export interface SpeechErrorEventLike {
  readonly error: string;
}
export interface SpeechRecognitionLike {
  lang: string;
  continuous: boolean;
  interimResults: boolean;
  onresult: ((e: SpeechResultEventLike) => void) | null;
  onerror: ((e: SpeechErrorEventLike) => void) | null;
  onend: (() => void) | null;
  start(): void;
  abort(): void;
}
type SpeechRecognitionConstructor = new () => SpeechRecognitionLike;

function browserRecognition(): SpeechRecognitionConstructor | undefined {
  const g = globalThis as {
    SpeechRecognition?: SpeechRecognitionConstructor;
    webkitSpeechRecognition?: SpeechRecognitionConstructor;
  };
  return g.SpeechRecognition ?? g.webkitSpeechRecognition;
}

/** Whether this browser has speech recognition. */
export function webSpeechAvailable(): boolean {
  return browserRecognition() !== undefined;
}

export interface WebSpeechOptions {
  /** Makes a recognizer. Default: the browser's. Set it for tests. */
  create?: () => SpeechRecognitionLike;
  now?: () => number;
  /** Delay before the first restart of a run that stopped at once; doubles each time. Default 250 ms. */
  restartDelayMs?: number;
  /** A run shorter than this that heard nothing counts as stopping at once. Default 1 s. */
  quickRunMs?: number;
  /** Runs in a row that stop at once before giving up. Default 6. */
  maxQuickRuns?: number;
}

const ERRORS: Record<string, string> = {
  "not-allowed":
    "Holler can't use the microphone. Allow it for this site in your browser's settings, then try again.",
  "service-not-allowed":
    "Your browser's speech recognition isn't allowed here. Check its settings, then try again.",
  "audio-capture": "No microphone was found. Connect one, then try again.",
};

export class WebSpeechProvider implements TranscriptionProvider {
  onResult: (r: ProviderResult) => void = () => {};
  onError?: (message: string) => void;

  readonly #create: () => SpeechRecognitionLike;
  readonly #now: () => number;
  readonly #restartDelay: number;
  readonly #quickRunMs: number;
  readonly #maxQuickRuns: number;

  #running = false;
  #language = "";
  #rec: SpeechRecognitionLike | null = null;
  #restart: ReturnType<typeof setTimeout> | null = null;
  /** Start of the session's clock: the first start(). */
  #t0: number | null = null;
  #runStart = 0;
  #heard = false;
  /** The error that ended the current run, if any. */
  #runError: string | null = null;
  #quickRuns = 0;
  /** Results of the current run already emitted as final. */
  #finals = 0;
  #open: { text: string; startMs: number } | null = null;

  constructor(opts: WebSpeechOptions = {}) {
    this.#create =
      opts.create ??
      (() => {
        const Recognition = browserRecognition();
        if (!Recognition) throw new Error("speech recognition isn't available");
        return new Recognition();
      });
    this.#now = opts.now ?? (() => performance.now());
    this.#restartDelay = opts.restartDelayMs ?? 250;
    this.#quickRunMs = opts.quickRunMs ?? 1_000;
    this.#maxQuickRuns = opts.maxQuickRuns ?? 6;
  }

  start(_audio: MediaStream | null, language: string): void {
    if (this.#running) return;
    this.#running = true;
    this.#language = language;
    this.#t0 ??= this.#now();
    this.#quickRuns = 0;
    this.#launch();
  }

  /** Stops, emitting any utterance in progress as final. Later events are ignored. */
  stop(): void {
    if (!this.#running) return;
    this.#running = false;
    if (this.#restart !== null) clearTimeout(this.#restart);
    this.#restart = null;
    const rec = this.#rec;
    this.#rec = null;
    rec?.abort();
    this.#closeOpen();
  }

  #launch(): void {
    this.#restart = null;
    let rec: SpeechRecognitionLike;
    try {
      rec = this.#create();
    } catch {
      this.#fail("Your browser doesn't support speech recognition.");
      return;
    }
    rec.lang = this.#language;
    rec.continuous = true;
    rec.interimResults = true;
    // Events from an earlier, stopped recognizer are ignored.
    rec.onresult = (e) => {
      if (rec === this.#rec) this.#results(e);
    };
    rec.onerror = (e) => {
      if (rec === this.#rec) this.#error(e.error);
    };
    rec.onend = () => {
      if (rec === this.#rec) this.#ended();
    };
    this.#rec = rec;
    this.#finals = 0;
    this.#heard = false;
    this.#runError = null;
    this.#runStart = this.#now();
    try {
      rec.start();
    } catch {
      this.#fail("Speech recognition couldn't start. Try again.");
    }
  }

  #results(e: SpeechResultEventLike): void {
    this.#heard = true;
    let interim = "";
    for (let i = this.#finals; i < e.results.length; i++) {
      const r = e.results[i];
      if (!r) continue;
      const text = (r[0]?.transcript ?? "").trim();
      if (r.isFinal && i === this.#finals && interim === "") {
        this.#final(text);
        this.#finals++;
      } else if (text) {
        interim = interim ? `${interim} ${text}` : text;
      }
    }
    if (interim) this.#interim(interim);
  }

  #interim(text: string): void {
    const at = this.#at();
    this.#open ??= { text, startMs: at };
    this.#open.text = text;
    this.onResult({ text, final: false, startMs: this.#open.startMs, endMs: at });
  }

  #final(text: string): void {
    const open = this.#open;
    if (!text && !open) return;
    const at = this.#at();
    this.#open = null;
    this.onResult({ text: text || open!.text, final: true, startMs: open?.startMs ?? at, endMs: at });
  }

  #closeOpen(): void {
    if (this.#open) this.#final("");
  }

  #error(code: string): void {
    this.#runError = code;
    const message =
      ERRORS[code] ??
      (code === "language-not-supported"
        ? `Your browser can't transcribe this language (${this.#language}).`
        : undefined);
    // Others, such as no-speech, network or aborted, end the run; #ended
    // restarts it.
    if (message) this.#fail(message);
  }

  #ended(): void {
    this.#rec = null;
    this.#closeOpen();
    if (!this.#running) return;
    const quick = !this.#heard && this.#now() - this.#runStart < this.#quickRunMs;
    this.#quickRuns = quick ? this.#quickRuns + 1 : 0;
    if (this.#quickRuns >= this.#maxQuickRuns) {
      // Chromium-based browsers other than Chrome, such as Vivaldi and Brave,
      // have the API but can't reach Google's speech service: every run ends
      // at once with "network", the same as when offline.
      this.#fail(
        this.#runError === "network"
          ? "Your browser's speech service isn't responding. Some browsers, such as Vivaldi and Brave, can't use it: try Chrome or Safari. Otherwise, check your connection and try again."
          : "Speech recognition keeps stopping. Try again.",
      );
      return;
    }
    const delay = this.#quickRuns === 0 ? 0 : this.#restartDelay * 2 ** (this.#quickRuns - 1);
    this.#restart = setTimeout(() => this.#launch(), delay);
  }

  #fail(message: string): void {
    this.stop();
    this.onError?.(message);
  }

  #at(): number {
    return Math.round(this.#now() - (this.#t0 ?? 0));
  }
}
