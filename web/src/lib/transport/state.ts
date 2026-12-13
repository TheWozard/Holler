import type { ConnectionState } from "../protocol";

/** Reports a ConnectionState only when it changes. */
export class StateReporter {
  readonly #emit: (state: ConnectionState) => void;
  #state: ConnectionState | null = null;

  /** `emit` is looked up on each change, so callers may set the callback late. */
  constructor(emit: (state: ConnectionState) => void) {
    this.#emit = emit;
  }

  get state(): ConnectionState | null {
    return this.#state;
  }

  set(state: ConnectionState): void {
    if (state === this.#state) return;
    this.#state = state;
    this.#emit(state);
  }
}
