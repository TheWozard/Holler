import { describe, expect, it } from "vitest";
import { isSessionId, parseHostMessage, parseWireMessage } from "./parse";

const SESSION = "q8Zr3vKfT0aW1nYbLx5uHg";
const segment = { id: 0, text: "Hi", final: true, startMs: 0, endMs: 300, rev: 1 };
const session = { id: SESSION, language: "en-US", createdAt: 1, status: "live" };

describe("parseWireMessage", () => {
  it("accepts version 1", () => {
    expect(parseWireMessage({ v: 1, iv: "a", ct: "b" })).toEqual({
      status: "ok",
      wire: { v: 1, iv: "a", ct: "b" },
    });
  });

  it("drops unknown envelope fields", () => {
    expect(parseWireMessage({ v: 1, iv: "a", ct: "b", x: 1 })).toEqual({
      status: "ok",
      wire: { v: 1, iv: "a", ct: "b" },
    });
  });

  it("reports a higher version", () => {
    expect(parseWireMessage({ v: 7 })).toEqual({ status: "newer-version", v: 7 });
  });
});

describe("parseHostMessage", () => {
  it("parses a segment message", () => {
    expect(parseHostMessage({ type: "segment", segment })).toEqual({ type: "segment", segment });
  });

  it("parses a session message, with and without a title", () => {
    expect(parseHostMessage({ type: "session", session, viewerCount: 0 })).toEqual({
      type: "session",
      session,
      viewerCount: 0,
    });
    const titled = { ...session, title: "Standup" };
    expect(parseHostMessage({ type: "session", session: titled, viewerCount: 2 })).toEqual({
      type: "session",
      session: titled,
      viewerCount: 2,
    });
  });

  it("ignores an unknown type", () => {
    expect(parseHostMessage({ type: "reaction", emoji: "👍" })).toBeNull();
  });

  it("drops unknown fields at every level", () => {
    const parsed = parseHostMessage({
      type: "segment",
      future: true,
      segment: { ...segment, speaker: "S1", confidence: 0.9 },
    });
    expect(parsed).toEqual({ type: "segment", segment: { ...segment, speaker: "S1" } });
  });

  it("does not carry over prototype tricks", () => {
    const parsed = parseHostMessage(
      JSON.parse(`{"type":"segment","segment":${JSON.stringify(segment)},"__proto__":{"x":1}}`),
    );
    expect(parsed && Object.getPrototypeOf(parsed)).toBe(Object.prototype);
    expect((parsed as unknown as Record<string, unknown>).x).toBeUndefined();
  });

  it.each([
    ["negative id", { ...segment, id: -1 }],
    ["fractional id", { ...segment, id: 1.5 }],
    ["text not a string", { ...segment, text: 3 }],
    ["final not a boolean", { ...segment, final: "yes" }],
    ["end before start", { ...segment, startMs: 500, endMs: 100 }],
    ["infinite time", { ...segment, endMs: Infinity }],
    ["missing rev", { ...segment, rev: undefined }],
    ["speaker not a string", { ...segment, speaker: 1 }],
  ])("refuses a segment with %s", (_, bad) => {
    expect(parseHostMessage({ type: "segment", segment: bad })).toBeNull();
  });

  it.each([
    ["bad id", { ...session, id: "short" }],
    ["unknown status", { ...session, status: "archived" }],
    ["title not a string", { ...session, title: 5 }],
    ["missing language", { ...session, language: undefined }],
  ])("refuses a session with %s", (_, bad) => {
    expect(parseHostMessage({ type: "session", session: bad, viewerCount: 1 })).toBeNull();
  });

  it("refuses a bad viewer count", () => {
    expect(parseHostMessage({ type: "session", session, viewerCount: -1 })).toBeNull();
    expect(parseHostMessage({ type: "session", session })).toBeNull();
  });
});

describe("isSessionId", () => {
  it("accepts 22 base64url characters only", () => {
    expect(isSessionId(SESSION)).toBe(true);
    expect(isSessionId("q8Zr3vKfT0aW1nYbLx5uH")).toBe(false);
    expect(isSessionId("q8Zr3vKfT0aW1nYbLx5u+g")).toBe(false);
    expect(isSessionId(42)).toBe(false);
  });
});
