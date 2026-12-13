// Encryption around the transports (docs/data-model.md section 5): messages
// are sealed before HostTransport.publish and opened after
// ViewerTransport.onMessage, so no adapter sees a key or plain text. It lives
// here because only this module touches the session key.
//
// Sealing and opening are asynchronous, and Web Crypto doesn't promise to
// finish them in the order they started, so each side runs them one at a
// time to keep the host's order.

import type {
  HostMessage,
  HostTransport,
  SessionId,
  ViewerTransport,
} from "../protocol";
import { open, seal, type OpenResult } from "./session-key";

export class SecureHost {
  readonly #transport: HostTransport;
  readonly #key: CryptoKey;
  readonly #sessionId: SessionId;
  #tail: Promise<unknown> = Promise.resolve();

  constructor(transport: HostTransport, key: CryptoKey, sessionId: SessionId) {
    this.#transport = transport;
    this.#key = key;
    this.#sessionId = sessionId;
  }

  /**
   * Encrypts and queues a message. Messages are published in the order of
   * calls. Resolves once the backend has it; rejects as publish does.
   */
  send(message: HostMessage): Promise<void> {
    const queued = this.#tail.then(async () => {
      const wire = await seal(this.#key, this.#sessionId, message);
      // Wrapped so this step finishes once the message is queued, not
      // delivered: the next message can be sealed meanwhile.
      return { delivered: this.#transport.publish(message.type, wire) };
    });
    this.#tail = queued.catch(() => {});
    return queued.then((q) => q.delivered);
  }
}

export class SecureViewer {
  /** Called with each delivered message, opened, in the order delivered. */
  onResult: (result: OpenResult) => void = () => {};

  readonly #key: CryptoKey;
  readonly #sessionId: SessionId;
  #tail: Promise<void> = Promise.resolve();

  constructor(transport: ViewerTransport, key: CryptoKey, sessionId: SessionId) {
    this.#key = key;
    this.#sessionId = sessionId;
    transport.onMessage = (data) => {
      this.#tail = this.#tail
        .then(async () => this.onResult(await open(this.#key, this.#sessionId, data)))
        // A throwing handler mustn't stop later messages.
        .catch((err: unknown) => reportError(err));
    };
  }
}
