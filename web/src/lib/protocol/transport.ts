// The transport interface (docs/data-model.md section 5). All backend-specific
// code lives behind these two interfaces. Transports carry WireMessages,
// already encrypted: no transport handles keys or plain text.

import type { HostMessage, SessionId, WireMessage } from "./types";

export type ConnectionState = "connecting" | "connected" | "reconnecting" | "disconnected";

/** Which kind of message a WireMessage carries; visible to the relay. */
export type MessageKind = HostMessage["type"];

export interface HostTransport {
  /**
   * Creates the session on the backend, with this host as its only
   * publisher. The title and language never reach the transport: the host
   * builds the Session itself and sends it encrypted.
   */
  createSession(): Promise<SessionId>;
  /**
   * Queues a message. Messages go out one at a time in the order given;
   * a failed attempt is retried until it succeeds or is refused. Resolves
   * once the backend has the message; rejects with a TransportError.
   */
  publish(kind: MessageKind, msg: WireMessage): Promise<void>;
  /** Called when the number of connected viewers changes. */
  onViewerCount: (count: number) => void;
  onConnectionState: (state: ConnectionState) => void;
  /**
   * Publishes nothing; the caller sends the final "ended" session message
   * first. Messages still queued are rejected.
   */
  close(): Promise<void>;
}

export interface ViewerTransport {
  /**
   * Subscribes anonymously. The latest session and segment messages arrive
   * first. Resolves once subscribed; rejects with a TransportError if the
   * backend refuses.
   */
  join(sessionId: SessionId): Promise<void>;
  /** A WireMessage as delivered: untrusted and not yet checked. */
  onMessage: (msg: unknown) => void;
  onConnectionState: (state: ConnectionState) => void;
  leave(): Promise<void>;
}

/**
 * Why a transport gave up. `retry` errors are handled inside transports
 * and never reach callers.
 * - refused: the backend refused this one message; later ones still go.
 * - fatal: the backend refused the host (signed out, wrong secret); the
 *   transport stops.
 * - closed: the transport was closed first.
 */
export type TransportErrorKind = "retry" | "refused" | "fatal" | "closed";

export class TransportError extends Error {
  override name = "TransportError";
  readonly kind: TransportErrorKind;

  constructor(kind: TransportErrorKind, message: string) {
    super(message);
    this.kind = kind;
  }
}
