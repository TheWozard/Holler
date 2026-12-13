// The viewer's side of a session: reads the join link, joins through the
// transport, opens each message and keeps the transcript
// (docs/data-model.md sections 1, 2 and 4). Everything shown came from the
// host and is untrusted: the page renders it as text only.

import { SecureViewer, readJoinLink, type OpenResult } from "../crypto";
import type { ConnectionState, Segment, Session, ViewerTransport } from "../protocol";
import { SegmentStore } from "../transcript";

/**
 * - joining: waiting for the first message
 * - ok: showing the session
 * - incomplete: the link has no key or the wrong one
 * - reload: the host runs a newer version of Holler
 */
export type ViewerPhase = "joining" | "ok" | "incomplete" | "reload";

export class ViewerSession {
  phase = $state<ViewerPhase>("joining");
  connection = $state<ConnectionState>("connecting");
  session = $state<Session | null>(null);
  segments = $state<Segment[]>([]);

  readonly #transport: ViewerTransport;
  readonly #store = new SegmentStore();
  #opened = 0;
  #closed = false;

  constructor(transport: ViewerTransport) {
    this.#transport = transport;
  }

  /** Joins the session in a join link's path and fragment. */
  async open(pathname: string, hash: string): Promise<void> {
    const link = await readJoinLink(pathname, hash);
    if (link.status !== "ok") {
      this.phase = "incomplete";
      return;
    }
    this.#transport.onConnectionState = (s) => (this.connection = s);
    new SecureViewer(this.#transport, link.key, link.sessionId).onResult = (r) => this.#apply(r);
    try {
      await this.#transport.join(link.sessionId);
    } catch {
      // Already reported as "disconnected".
    }
  }

  async close(): Promise<void> {
    if (this.#closed) return;
    this.#closed = true;
    await this.#transport.leave();
  }

  #apply(r: OpenResult): void {
    if (this.#closed || this.phase === "incomplete" || this.phase === "reload") return;
    switch (r.status) {
      case "ok": {
        this.#opened++;
        this.phase = "ok";
        const m = r.message;
        if (m.type === "session") {
          this.session = m.session;
          if (m.session.status === "ended") void this.close();
        } else if (this.#store.apply(m.segment)) {
          this.segments = this.#store.segments();
        }
        return;
      }
      case "newer-version":
        this.phase = "reload";
        void this.close();
        return;
      case "undecryptable":
        // Only the host can publish, so a message that won't open means this
        // link has the wrong key. Once one has opened, the key is right.
        if (this.#opened === 0) {
          this.phase = "incomplete";
          void this.close();
        }
        return;
      case "ignored":
        return;
    }
  }
}
