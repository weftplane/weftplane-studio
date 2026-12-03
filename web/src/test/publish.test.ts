import { describe, expect, it } from "vitest";
import { Problem } from "../api/client.js";
import { displayPublishOutcome, displayPublishProblem, PENDING_DISPLAY } from "../lib/publish.js";

describe("displayPublishOutcome", () => {
  it("passes the 201 published outcome through verbatim with the revision", () => {
    const display = displayPublishOutcome({ outcome: "published", revision: 8 });
    expect(display.outcome).toBe("published");
    expect(display.pending).toBe(false);
    expect(display.failed).toBe(false);
    expect(display.revision).toBe(8);
  });

  it("renders a 202 pending outcome, resolved by polling the draft", () => {
    const display = displayPublishOutcome({ status: "pending" });
    expect(display).toEqual({ ...PENDING_DISPLAY, detail: expect.any(String) });
    expect(display.outcome).toBeNull();
    expect(display.pending).toBe(true);
  });

  it("surfaces an unrecognized response rather than guessing", () => {
    const display = displayPublishOutcome({} as Parameters<typeof displayPublishOutcome>[0]);
    expect(display.failed).toBe(true);
    expect(display.detail).toMatch(/unrecognized/);
  });
});

describe("displayPublishProblem", () => {
  it("names the piece from a studio-not-publishable problem", () => {
    const problem = new Problem(
      409,
      "https://weftplane.io/problems/studio-not-publishable",
      "Publish rejected",
      "piece legacy-runner no longer resolves (tombstoned since composition)",
      { kind: "subAgent", name: "legacy-runner", digest: "sha256:external", reason: "tombstoned" },
    );
    const display = displayPublishProblem(problem);
    expect(display.outcome).toBe("failed");
    expect(display.failed).toBe(true);
    expect(display.piece).toBe("legacy-runner");
  });

  it("recovers the piece name from detail when the extension is absent", () => {
    const problem = new Problem(409, "studio-not-publishable", "Publish rejected", "piece ghost-piece failed validation");
    expect(displayPublishProblem(problem).piece).toBe("ghost-piece");
  });

  it("falls back to the title when no detail exists", () => {
    const problem = new Problem(500, "upstream", "Request failed (500)");
    const display = displayPublishProblem(problem);
    expect(display.failed).toBe(true);
    expect(display.detail).toBe("Request failed (500)");
    expect(display.piece).toBeUndefined();
  });
});
