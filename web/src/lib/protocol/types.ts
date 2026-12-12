// Types shared by host and viewer. See docs/data-model.md.

/** 128 random bits from holler, as 22 base64url characters. */
export type SessionId = string;

export type SessionStatus = "live" | "paused" | "ended";

export interface Session {
  id: SessionId;
  /** Optional, shown to viewers ("Tuesday standup"). */
  title?: string;
  /** BCP 47 tag of the spoken language, e.g. "en-US". */
  language: string;
  /** Unix ms. */
  createdAt: number;
  status: SessionStatus;
}

/** 0, 1, 2, … assigned by the host, never reused. */
export type SegmentId = number;

export interface Segment {
  id: SegmentId;
  text: string;
  /** false = still being revised by the provider. */
  final: boolean;
  /** Offset from session start (audio time). */
  startMs: number;
  endMs: number;
  /** Starts at 0, +1 on every change to this segment. */
  rev: number;
  /** Reserved for later: speaker label, e.g. "S1". */
  speaker?: string;
}

export interface SessionMessage {
  type: "session";
  session: Session;
  viewerCount: number;
}

export interface SegmentMessage {
  type: "segment";
  /** The full segment, replacing any earlier rev. */
  segment: Segment;
}

export type HostMessage = SessionMessage | SegmentMessage;

/** The protocol version this build speaks. */
export const PROTOCOL_VERSION = 1;

/** What transports carry: a HostMessage, encrypted. */
export interface WireMessage {
  /** Protocol version, readable without the key. */
  v: typeof PROTOCOL_VERSION;
  /** base64url, 12 random bytes, new for every message. */
  iv: string;
  /** base64url, AES-256-GCM encryption of the HostMessage JSON. */
  ct: string;
}
