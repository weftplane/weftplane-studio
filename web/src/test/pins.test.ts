import { describe, expect, it } from "vitest";
import { firstPinError, pinError } from "../lib/pins.js";
import { encodeValueEntry, isSecretRef, parseValueEntry } from "../lib/values.js";

const VALID = "sha256:" + "0c3d".repeat(16);

describe("pinError (client-side display mirror; the server is authoritative)", () => {
  it("accepts a well-formed digest pin", () => {
    expect(pinError("skill", VALID)).toBeNull();
  });

  it("accepts the external sentinel for tools only", () => {
    expect(pinError("tool", "sha256:external")).toBeNull();
    expect(pinError("skill", "sha256:external")).toMatch(/only valid for tool referrals/);
    expect(pinError("prompt", "sha256:external")).toMatch(/only valid for tool referrals/);
  });

  it("rejects floating version tags with the rule named", () => {
    expect(pinError("mcp", "2.1.0")).toMatch(/floating tags are rejected/);
    expect(pinError("mcp", "v2")).toMatch(/floating tags are rejected/);
  });

  it("rejects malformed digests", () => {
    expect(pinError("tool", "sha256:" + "0c3d".repeat(15))).toMatch(/not a digest pin/); // 60 hex
    expect(pinError("tool", "sha256:" + "0c3d".repeat(17))).toMatch(/not a digest pin/); // 68 hex
    expect(pinError("tool", "sha256:" + "0C3D".repeat(16))).toMatch(/not a digest pin/); // uppercase
    expect(pinError("tool", "sha256:" + "0g3d".repeat(16))).toMatch(/not a digest pin/); // non-hex
    expect(pinError("tool", "md5:abc")).toMatch(/not a digest pin/);
  });

  it("names the first invalid piece via firstPinError", () => {
    const hit = firstPinError([
      { kind: "prompt", name: "good", digest: VALID },
      { kind: "skill", name: "bad", digest: "latest" },
    ]);
    expect(hit?.ref.name).toBe("bad");
    expect(hit?.error).toMatch(/floating tags are rejected/);
    expect(firstPinError([{ kind: "prompt", name: "good", digest: VALID }])).toBeNull();
  });
});

describe("value entries", () => {
  it("parses plain and reference entries", () => {
    expect(parseValueEntry("logLevel", "plain:info")).toEqual({ key: "logLevel", type: "plain", value: "info" });
    expect(parseValueEntry("apiKey", "secretKeyRef:provider-credentials/key")).toEqual({
      key: "apiKey",
      type: "secretRef",
      value: "provider-credentials/key",
    });
    // unprefixed values are treated as plain scalars
    expect(parseValueEntry("n", "3")).toEqual({ key: "n", type: "plain", value: "3" });
  });

  it("round-trips through encodeValueEntry", () => {
    expect(encodeValueEntry({ key: "logLevel", type: "plain", value: "info" })).toBe("plain:info");
    expect(encodeValueEntry({ key: "apiKey", type: "secretRef", value: "provider-credentials/key" })).toBe(
      "secretKeyRef:provider-credentials/key",
    );
  });

  it("identifies reference entries (never rendered as editable inputs)", () => {
    expect(isSecretRef("secretKeyRef:provider-credentials/key")).toBe(true);
    expect(isSecretRef("plain:info")).toBe(false);
  });
});
