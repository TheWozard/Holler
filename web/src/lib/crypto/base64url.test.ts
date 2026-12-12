import { describe, expect, it } from "vitest";
import { Base64urlError, decode, encode } from "./base64url";

describe("base64url", () => {
  it("matches RFC 4648 test vectors, unpadded", () => {
    const vectors: [string, string][] = [
      ["", ""],
      ["f", "Zg"],
      ["fo", "Zm8"],
      ["foo", "Zm9v"],
      ["foob", "Zm9vYg"],
      ["fooba", "Zm9vYmE"],
      ["foobar", "Zm9vYmFy"],
    ];
    for (const [plain, encoded] of vectors) {
      const bytes = new TextEncoder().encode(plain);
      expect(encode(bytes)).toBe(encoded);
      expect(decode(encoded)).toEqual(bytes);
    }
  });

  it("uses - and _ instead of + and /", () => {
    expect(encode(new Uint8Array([0xfb, 0xff]))).toBe("-_8");
  });

  it("round-trips every byte value and length", () => {
    for (let len = 0; len < 70; len++) {
      const bytes = new Uint8Array(len).map((_, i) => (i * 37 + len) & 0xff);
      expect(decode(encode(bytes))).toEqual(bytes);
    }
  });

  it.each([
    ["padding", "Zg=="],
    ["standard alphabet", "+/8"],
    ["whitespace", "Zm9 v"],
    ["non-ASCII", "Zm9é"],
    ["impossible length", "Zm9vY"],
    ["non-canonical ending", "Zh"],
  ])("refuses %s", (_, input) => {
    expect(() => decode(input)).toThrow(Base64urlError);
  });
});
