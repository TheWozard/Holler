// The session key and end-to-end encryption (docs/data-model.md section 4).
// This is the only module that touches the key. Keys are imported as
// non-extractable CryptoKeys, so once imported no code can read them back.
// Errors never include key material.

import {
  parseHostMessage,
  parseWireMessage,
  type HostMessage,
  type SessionId,
  type WireMessage,
  PROTOCOL_VERSION,
} from "../protocol";
import { decode, encode } from "./base64url";

export const KEY_BYTES = 32;
/** 32 bytes as unpadded base64url. */
export const ENCODED_KEY_LENGTH = 43;
export const IV_BYTES = 12;
const TAG_BYTES = 16;

export class KeyFormatError extends Error {
  override name = "KeyFormatError";
}

const encoder = new TextEncoder();
const decoder = new TextDecoder("utf-8", { fatal: true });

/** Binds each message to its session, so one copied from another fails. */
const aad = (sessionId: SessionId) =>
  encoder.encode(`holler:${PROTOCOL_VERSION}:${sessionId}`);

function importRaw(raw: Uint8Array<ArrayBuffer>): Promise<CryptoKey> {
  return crypto.subtle.importKey("raw", raw, { name: "AES-GCM" }, false, [
    "encrypt",
    "decrypt",
  ]);
}

/**
 * Makes a key for a new session. `encoded` goes into the join link after
 * `#` and nowhere else.
 */
export async function generateSessionKey(): Promise<{ key: CryptoKey; encoded: string }> {
  const raw = crypto.getRandomValues(new Uint8Array(KEY_BYTES));
  try {
    return { key: await importRaw(raw), encoded: encode(raw) };
  } finally {
    raw.fill(0);
  }
}

/** Imports the key from a join link's fragment. Throws KeyFormatError. */
export async function importSessionKey(encoded: string): Promise<CryptoKey> {
  if (encoded.length !== ENCODED_KEY_LENGTH) throw new KeyFormatError("wrong key length");
  let raw: Uint8Array<ArrayBuffer>;
  try {
    raw = decode(encoded);
  } catch {
    throw new KeyFormatError("key is not base64url");
  }
  try {
    return await importRaw(raw);
  } finally {
    raw.fill(0);
  }
}

/** Encrypts a message for publishing, with a fresh random IV. */
export async function seal(
  key: CryptoKey,
  sessionId: SessionId,
  message: HostMessage,
): Promise<WireMessage> {
  const iv = crypto.getRandomValues(new Uint8Array(IV_BYTES));
  const ct = await crypto.subtle.encrypt(
    { name: "AES-GCM", iv, additionalData: aad(sessionId) },
    key,
    encoder.encode(JSON.stringify(message)),
  );
  return { v: PROTOCOL_VERSION, iv: encode(iv), ct: encode(new Uint8Array(ct)) };
}

export type OpenResult =
  | { status: "ok"; message: HostMessage }
  /** Decrypted, but not a message this version knows: drop it quietly. */
  | { status: "ignored" }
  /** From a newer host: ask the viewer to reload. */
  | { status: "newer-version"; v: number }
  /** Wrong key, tampered, from another session, or malformed: drop it. */
  | { status: "undecryptable" };

/** Checks, decrypts and parses whatever a transport delivered. */
export async function open(
  key: CryptoKey,
  sessionId: SessionId,
  data: unknown,
): Promise<OpenResult> {
  const parsed = parseWireMessage(data);
  if (parsed.status === "newer-version") return parsed;
  if (parsed.status === "invalid") return { status: "undecryptable" };

  let iv: Uint8Array<ArrayBuffer>;
  let ct: Uint8Array<ArrayBuffer>;
  try {
    iv = decode(parsed.wire.iv);
    ct = decode(parsed.wire.ct);
  } catch {
    return { status: "undecryptable" };
  }
  if (iv.length !== IV_BYTES || ct.length < TAG_BYTES) return { status: "undecryptable" };

  let plain: ArrayBuffer;
  try {
    plain = await crypto.subtle.decrypt(
      { name: "AES-GCM", iv, additionalData: aad(sessionId) },
      key,
      ct,
    );
  } catch {
    return { status: "undecryptable" };
  }

  let json: unknown;
  try {
    json = JSON.parse(decoder.decode(plain));
  } catch {
    return { status: "ignored" };
  }
  const message = parseHostMessage(json);
  return message ? { status: "ok", message } : { status: "ignored" };
}
