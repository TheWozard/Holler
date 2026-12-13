// Join links (docs/data-model.md section 1): https://<host>/j/<sessionId>#<key>.
// The key travels only in the fragment, which browsers never send to a
// server. Building and reading links lives here because the fragment is the
// session key.

import { isSessionId, type SessionId } from "../protocol";
import { generateSessionKey, importSessionKey } from "./session-key";

const PATH = /^\/j\/([^/]+)$/;

/** Makes the key for a new session, and the link that carries it. */
export async function newSessionLink(
  origin: string,
  sessionId: SessionId,
): Promise<{ key: CryptoKey; joinUrl: string }> {
  const { key, encoded } = await generateSessionKey();
  return { key, joinUrl: `${origin}/j/${sessionId}#${encoded}` };
}

export type JoinLink =
  | { status: "ok"; sessionId: SessionId; key: CryptoKey }
  /** No session ID, or no key or a malformed one: scan the QR code again. */
  | { status: "incomplete" };

/** Reads a join link from the page's path and fragment (location.hash). */
export async function readJoinLink(pathname: string, hash: string): Promise<JoinLink> {
  const sessionId = PATH.exec(pathname)?.[1];
  if (!isSessionId(sessionId)) return { status: "incomplete" };
  try {
    return { status: "ok", sessionId, key: await importSessionKey(hash.replace(/^#/, "")) };
  } catch {
    return { status: "incomplete" };
  }
}
