// Parsers for untrusted input. Everything a viewer receives was published by
// someone else, so it is checked field by field and copied into fresh objects:
// unknown fields are dropped, never passed on.

import {
  PROTOCOL_VERSION,
  type HostMessage,
  type Segment,
  type Session,
  type SessionStatus,
  type WireMessage,
} from "./types";

type Obj = Record<string, unknown>;

const isObj = (x: unknown): x is Obj =>
  typeof x === "object" && x !== null && !Array.isArray(x);
const isCount = (x: unknown): x is number => Number.isSafeInteger(x) && (x as number) >= 0;
const isTime = (x: unknown): x is number =>
  typeof x === "number" && Number.isFinite(x) && x >= 0;
const STATUSES: readonly SessionStatus[] = ["live", "paused", "ended"];

const SESSION_ID = /^[A-Za-z0-9_-]{22}$/;

/** Whether s has the shape of a session ID: 22 base64url characters. */
export function isSessionId(s: unknown): s is string {
  return typeof s === "string" && SESSION_ID.test(s);
}

export type WireParse =
  | { status: "ok"; wire: WireMessage }
  /** Sent by a newer host; the viewer should ask for a reload. */
  | { status: "newer-version"; v: number }
  | { status: "invalid" };

/** Checks the unencrypted envelope. */
export function parseWireMessage(data: unknown): WireParse {
  if (!isObj(data)) return { status: "invalid" };
  const { v, iv, ct } = data;
  if (!Number.isSafeInteger(v)) return { status: "invalid" };
  if ((v as number) > PROTOCOL_VERSION) return { status: "newer-version", v: v as number };
  if (v !== PROTOCOL_VERSION) return { status: "invalid" };
  if (typeof iv !== "string" || typeof ct !== "string") return { status: "invalid" };
  return { status: "ok", wire: { v: PROTOCOL_VERSION, iv, ct } };
}

/**
 * Checks a decrypted message. Returns null for an unknown `type` (to be
 * ignored, as the protocol requires) or a malformed message.
 */
export function parseHostMessage(data: unknown): HostMessage | null {
  if (!isObj(data)) return null;
  switch (data.type) {
    case "session": {
      const session = parseSession(data.session);
      if (!session || !isCount(data.viewerCount)) return null;
      return { type: "session", session, viewerCount: data.viewerCount };
    }
    case "segment": {
      const segment = parseSegment(data.segment);
      return segment && { type: "segment", segment };
    }
    default:
      return null;
  }
}

function parseSession(x: unknown): Session | null {
  if (!isObj(x)) return null;
  const { id, title, language, createdAt, status } = x;
  if (!isSessionId(id) || typeof language !== "string" || !isTime(createdAt)) return null;
  if (!STATUSES.includes(status as SessionStatus)) return null;
  if (title !== undefined && typeof title !== "string") return null;
  const session: Session = { id, language, createdAt, status: status as SessionStatus };
  if (title !== undefined) session.title = title;
  return session;
}

function parseSegment(x: unknown): Segment | null {
  if (!isObj(x)) return null;
  const { id, text, final, startMs, endMs, rev, speaker } = x;
  if (!isCount(id) || typeof text !== "string" || typeof final !== "boolean") return null;
  if (!isTime(startMs) || !isTime(endMs) || endMs < startMs || !isCount(rev)) return null;
  if (speaker !== undefined && typeof speaker !== "string") return null;
  const segment: Segment = { id, text, final, startMs, endMs, rev };
  if (speaker !== undefined) segment.speaker = speaker;
  return segment;
}
