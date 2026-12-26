import { describe, expect, it } from "vitest";
import { normalizeCatalogKind, normalizeCatalogResponse } from "../api/studio.js";

const DIGEST_A = `sha256:${"a".repeat(64)}` as const;
const DIGEST_B = `sha256:${"b".repeat(64)}` as const;

describe("normalizeCatalogResponse", () => {
  it("maps the Registry browse shape to UI catalog entries", () => {
    const doc = normalizeCatalogResponse({
      results: [
        {
          id: "a1",
          type: "agent",
          name: "legacy-runner",
          workspaceId: "ws-1",
          description: "Unmaintained sub-agent.",
          deprecated: true,
          latest: { version: "0.3.0", digest: DIGEST_A, policyState: "pending" },
          curation: "none",
          cosignStatus: "unchecked",
        },
        {
          id: "p1",
          type: "prompt",
          name: "triage-system",
          workspaceId: "ws-1",
          latest: { version: "2.0.1", digest: DIGEST_B, policy_state: "clear" },
          cosign_status: "unsigned",
        },
      ],
      facets: { types: { prompt: 1, agent: 1 } },
      nextCursor: "cur-2",
    });

    expect(doc.nextCursor).toBe("cur-2");
    expect(doc.items).toHaveLength(2);
    expect(doc.items[0]).toMatchObject({
      id: "a1",
      kind: "subAgent",
      name: "legacy-runner",
      workspaceId: "ws-1",
      description: "Unmaintained sub-agent.",
      deprecated: true,
      latest: { version: "0.3.0", digest: DIGEST_A, policy_state: "pending" },
      curation: "none",
      cosign_status: "unchecked",
    });
    expect(doc.items[1]).toMatchObject({
      id: "p1",
      kind: "prompt",
      latest: { version: "2.0.1", digest: DIGEST_B, policy_state: "clear" },
      cosign_status: "unsigned",
    });
  });

  it("keeps latest absent and does not backfill cosign from latest", () => {
    const doc = normalizeCatalogResponse({
      results: [
        {
          id: "x",
          type: "skill",
          name: "no-cosign",
          workspaceId: "ws-1",
          latest: { version: "1.0.0", digest: DIGEST_A, policyState: "clear", cosignStatus: "verified" },
        },
        { id: "y", type: "tool", name: "no-latest", workspaceId: "ws-1" },
      ],
    });

    expect(doc.nextCursor).toBeNull();
    expect(doc.items[0].cosign_status).toBeUndefined();
    expect(doc.items[1].latest).toBeUndefined();
  });

  it("accepts the legacy UI {items} shape", () => {
    const doc = normalizeCatalogResponse({
      items: [
        {
          id: "l1",
          kind: "subAgent",
          name: "legacy-runner",
          workspaceId: "ws-1",
          latest: { version: "0.3.0", digest: DIGEST_A, policy_state: "clear" },
          curation: "community",
          cosign_status: "error",
        },
      ],
      nextCursor: null,
    });

    expect(doc.nextCursor).toBeNull();
    expect(doc.items).toHaveLength(1);
    expect(doc.items[0]).toMatchObject({
      id: "l1",
      kind: "subAgent",
      latest: { version: "0.3.0", digest: DIGEST_A, policy_state: "clear" },
      curation: "community",
      cosign_status: "error",
    });
  });

  it("drops entries with unsupported kinds", () => {
    const doc = normalizeCatalogResponse({
      results: [
        { id: "bad", type: "dataset", name: "ignored", workspaceId: "ws-1" },
        { id: "ok", type: "agent", name: "kept", workspaceId: "ws-1" },
      ],
    });
    expect(doc.items.map((e) => e.id)).toEqual(["ok"]);
    expect(doc.items[0].kind).toBe("subAgent");
  });

  it("fails closed on unknown policy states and drops malformed entries", () => {
    const doc = normalizeCatalogResponse({
      results: [
        {
          id: "p1",
          type: "prompt",
          name: "weird-state",
          workspaceId: "ws-1",
          latest: { version: "1", digest: DIGEST_A, policyState: "bogus" },
        },
        {
          id: "p2",
          type: "prompt",
          name: "missing-state",
          workspaceId: "ws-1",
          latest: { version: "1", digest: DIGEST_A },
        },
        {
          id: "p3",
          type: "prompt",
          name: "numeric-state",
          workspaceId: "ws-1",
          latest: { version: "1", digest: DIGEST_A, policyState: 7 },
        },
        { type: "prompt", name: "no-id", workspaceId: "ws-1" },
        { id: "p4", type: "prompt", name: "", workspaceId: "ws-1" },
        { id: "p5", type: "prompt", name: "snake", workspace_id: "ws-2" },
      ],
    });
    expect(doc.items.map((e) => e.id)).toEqual(["p1", "p2", "p3", "p5"]);
    expect(doc.items.map((e) => e.latest?.policy_state)).toEqual([
      "pending",
      "pending",
      "pending",
      undefined,
    ]);
    expect(doc.items[3].workspaceId).toBe("ws-2");
    expect(normalizeCatalogResponse(null)).toEqual({ items: [], nextCursor: null });
  });

  it("validates catalog kinds", () => {
    expect(normalizeCatalogKind("agent")).toBe("subAgent");
    expect(normalizeCatalogKind("subAgent")).toBe("subAgent");
    expect(normalizeCatalogKind("prompt")).toBe("prompt");
    expect(normalizeCatalogKind("dataset")).toBeNull();
    expect(normalizeCatalogKind(undefined)).toBeNull();
  });
});
