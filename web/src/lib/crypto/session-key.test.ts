import { describe, expect, it } from "vitest";
import type { HostMessage, WireMessage } from "../protocol";
import { decode, encode } from "./base64url";
import {
  ENCODED_KEY_LENGTH,
  KeyFormatError,
  generateSessionKey,
  importSessionKey,
  open,
  seal,
} from "./session-key";

const SESSION = "q8Zr3vKfT0aW1nYbLx5uHg";
const OTHER_SESSION = "AAAAAAAAAAAAAAAAAAAAAA";

const segmentMessage: HostMessage = {
  type: "segment",
  segment: { id: 3, text: "Hello there", final: false, startMs: 0, endMs: 900, rev: 2 },
};
const sessionMessage: HostMessage = {
  type: "session",
  session: { id: SESSION, title: "Standup", language: "en-US", createdAt: 1, status: "live" },
  viewerCount: 4,
};

/** Flips one bit in a base64url field's decoded bytes. */
function flipByte(field: string, index: number): string {
  const bytes = decode(field);
  bytes[index] = (bytes[index] ?? 0) ^ 0x01;
  return encode(bytes);
}

describe("session key", () => {
  it("encodes 32 bytes as 43 base64url characters", async () => {
    const { encoded } = await generateSessionKey();
    expect(encoded).toHaveLength(ENCODED_KEY_LENGTH);
    expect(encoded).toMatch(/^[A-Za-z0-9_-]{43}$/);
    expect(decode(encoded)).toHaveLength(32);
  });

  it("imports the encoded key, which opens what the original sealed", async () => {
    const { key, encoded } = await generateSessionKey();
    const imported = await importSessionKey(encoded);
    const wire = await seal(key, SESSION, segmentMessage);
    expect(await open(imported, SESSION, wire)).toEqual({ status: "ok", message: segmentMessage });
  });

  it("makes keys that can't be read back", async () => {
    const { key } = await generateSessionKey();
    expect(key.extractable).toBe(false);
    expect((await importSessionKey(encode(new Uint8Array(32)))).extractable).toBe(false);
  });

  it.each([
    ["empty", ""],
    ["too short", "A".repeat(42)],
    ["too long", "A".repeat(44)],
    ["16 bytes", encode(new Uint8Array(16))],
    ["not base64url", "!".repeat(43)],
    ["padded", encode(new Uint8Array(31)) + "=="],
    ["non-canonical", "A".repeat(42) + "B"],
  ])("refuses a key that is %s", async (_, encoded) => {
    await expect(importSessionKey(encoded)).rejects.toThrow(KeyFormatError);
  });

  it("keeps the key out of error messages", async () => {
    const bad = "Zm9v" + "!".repeat(39);
    const err = await importSessionKey(bad).catch((e: unknown) => e);
    expect(String(err)).not.toContain(bad);
  });
});

describe("seal and open", () => {
  it("round-trips both message types", async () => {
    const { key } = await generateSessionKey();
    for (const message of [segmentMessage, sessionMessage]) {
      const wire = await seal(key, SESSION, message);
      expect(wire.v).toBe(1);
      expect(await open(key, SESSION, wire)).toEqual({ status: "ok", message });
    }
  });

  it("round-trips non-ASCII text", async () => {
    const { key } = await generateSessionKey();
    const message: HostMessage = {
      type: "segment",
      segment: { ...segmentMessage.segment, text: "Grüße, 你好 👋" },
    } as HostMessage;
    expect(await open(key, SESSION, await seal(key, SESSION, message))).toEqual({
      status: "ok",
      message,
    });
  });

  it("puts no plain text on the wire", async () => {
    const { key } = await generateSessionKey();
    const wire = await seal(key, SESSION, segmentMessage);
    const json = JSON.stringify(wire);
    expect(json).not.toContain("Hello");
    expect(Object.keys(wire).sort()).toEqual(["ct", "iv", "v"]);
  });

  it("fails with the wrong key", async () => {
    const a = await generateSessionKey();
    const b = await generateSessionKey();
    const wire = await seal(a.key, SESSION, segmentMessage);
    expect(await open(b.key, SESSION, wire)).toEqual({ status: "undecryptable" });
  });

  it("fails for a message from another session", async () => {
    const { key } = await generateSessionKey();
    const wire = await seal(key, OTHER_SESSION, segmentMessage);
    expect(await open(key, SESSION, wire)).toEqual({ status: "undecryptable" });
  });

  it("fails if any one byte of the ciphertext, tag or IV changes", async () => {
    const { key } = await generateSessionKey();
    const wire = await seal(key, SESSION, segmentMessage);
    const ctLength = decode(wire.ct).length;
    for (let i = 0; i < ctLength; i++) {
      const tampered = { ...wire, ct: flipByte(wire.ct, i) };
      expect(await open(key, SESSION, tampered)).toEqual({ status: "undecryptable" });
    }
    for (let i = 0; i < 12; i++) {
      const tampered = { ...wire, iv: flipByte(wire.iv, i) };
      expect(await open(key, SESSION, tampered)).toEqual({ status: "undecryptable" });
    }
  });

  it("fails for missing or malformed fields", async () => {
    const { key } = await generateSessionKey();
    const wire = await seal(key, SESSION, segmentMessage);
    const cases: unknown[] = [
      null,
      "text",
      [],
      {},
      { iv: wire.iv, ct: wire.ct },
      { v: 1, ct: wire.ct },
      { v: 1, iv: wire.iv },
      { ...wire, v: "1" },
      { ...wire, v: 0 },
      { ...wire, v: 1.5 },
      { ...wire, iv: 12 },
      { ...wire, iv: wire.iv + "A" },
      { ...wire, iv: encode(new Uint8Array(16)) },
      { ...wire, iv: "*".repeat(16) },
      { ...wire, ct: "" },
      { ...wire, ct: wire.ct.slice(0, 20) },
      { ...wire, ct: wire.ct + "=" },
    ];
    for (const data of cases) {
      expect(await open(key, SESSION, data), JSON.stringify(data)).toEqual({
        status: "undecryptable",
      });
    }
  });

  it("reports a newer protocol version without decrypting", async () => {
    const { key } = await generateSessionKey();
    expect(await open(key, SESSION, { v: 2, iv: "x", ct: "y", extra: true })).toEqual({
      status: "newer-version",
      v: 2,
    });
  });

  it("ignores a message of unknown type that decrypts", async () => {
    const { key } = await generateSessionKey();
    const unknown = { type: "reaction", emoji: "👍" } as unknown as HostMessage;
    expect(await open(key, SESSION, await seal(key, SESSION, unknown))).toEqual({
      status: "ignored",
    });
  });

  it("uses a new IV for every message (100,000 messages)", async () => {
    const { key } = await generateSessionKey();
    const seen = new Set<string>();
    const batch = 1000;
    for (let i = 0; i < 100_000; i += batch) {
      const wires: WireMessage[] = await Promise.all(
        Array.from({ length: batch }, () => seal(key, SESSION, segmentMessage)),
      );
      for (const w of wires) seen.add(w.iv);
    }
    expect(seen.size).toBe(100_000);
  }, 60_000);
});
