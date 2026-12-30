// @vitest-environment jsdom
import { beforeEach, describe, expect, it } from "vitest";
import { setAccessToken } from "../api/client.js";
import type { Digest } from "../api/types.js";
import { getDraft, getRevision, getWhoami, listCatalog, listRevisions, publishDraft, saveRevision, listEvalSets, createEvalSet, publishEvalSetVersion, validateWorkflowText, createWorkflowText, listRuns, submitRun, cancelRun, listRunResults } from "../api/studio.js";
import {
  DEMO_DRAFT_ID,
  DIGEST_LEGACY_RUNNER,
  RELEASE_DIGEST,
  REVISION_HASH_6,
  revision7,
  WORKSPACE,
  WORKSPACE_ID,
} from "../mocks/fixtures.js";
import { installMockFetch } from "../mocks/mockFetch.js";

installMockFetch();

beforeEach(() => setAccessToken("test-token"));

// Drives the demo path end-to-end against the mock surface: compose from
// catalog pieces, save revisions, publish — the done-when for the surface.
describe("mock demo path", () => {
  it("exchanges a login token for an in-memory session", async () => {
    const res = await fetch("/auth/login", { method: "POST", body: JSON.stringify({ token: "core-token" }) });
    expect(res.status).toBe(200);
    const doc = (await res.json()) as { accessToken: string; expiresAt: string };
    expect(doc.accessToken).toBe("mock-core-access-token");
    expect(Date.parse(doc.expiresAt)).toBeGreaterThan(Date.now());
  });

  it("exposes the resolved principal with workspace bindings", async () => {
    const who = await getWhoami();
    expect(who.principal.id).toBe("u-ada");
    expect(who.bindings.some((b) => b.workspace === WORKSPACE)).toBe(true);
    expect(who.bindings.some((b) => b.workspaceId === WORKSPACE_ID)).toBe(true);
  });

  it("serves per-kind catalog panes", async () => {
    const doc = await listCatalog(WORKSPACE_ID, "skill");
    expect(doc.items.map((i) => i.name)).toContain("incident-writeup");
    expect(doc.items.every((i) => i.kind === "skill")).toBe(true);
    expect(doc.nextCursor).toBeNull();
  });

  it("normalizes Registry agent results to subAgent", async () => {
    const doc = await listCatalog(WORKSPACE_ID, "subAgent");
    const legacy = doc.items.find((i) => i.name === "legacy-runner");
    expect(legacy?.kind).toBe("subAgent");
    expect(legacy?.latest?.policy_state).toBe("clear");
    expect(legacy?.cosign_status).toBe("error");
    expect(legacy?.workspaceId).toBe(WORKSPACE_ID);
  });

  it("saves a revision with resolved pins and a content hash", async () => {
    const rev = await saveRevision(WORKSPACE_ID, DEMO_DRAFT_ID, {
      name: revision7.name,
      base: revision7.base,
      values: revision7.values,
    });
    expect(rev.revision).toBe(8);
    expect(rev.revisionHash).toMatch(/^sha256:[a-f0-9]{64}$/);
    expect(rev.pieces.find((p) => p.name === "incident-writeup")?.policy_state).toBe("pending");
    expect(rev.pieces.find((p) => p.name === "kubernetes-logs")?.digest).toBe("sha256:external");
    expect(rev.pieces.find((p) => p.name === "kubernetes-logs")?.source_referral).toBe("https://github.com/org/repo@v2.1.0");
  });

  it("rejects floating tags with the piece named", async () => {
    const bad = structuredClone(revision7);
    // Deliberately invalid pin: the shape check is the server's job.
    bad.base = { ...bad.base, skills: [{ kind: "skill", name: "incident-writeup", digest: "v0.9.0" as Digest }] };
    await expect(
      saveRevision(WORKSPACE_ID, DEMO_DRAFT_ID, { name: bad.name, base: bad.base, values: bad.values }),
    ).rejects.toMatchObject({ status: 422, piece: { name: "incident-writeup" } });
  });

  it("returns pending on the first publish, resolved by polling the draft", async () => {
    // The current revision still carries the pending skill from the save above.
    const first = await publishDraft(WORKSPACE_ID, DEMO_DRAFT_ID, revision7.revisionHash, "key-pending");
    expect(first).toEqual({ status: "pending" });
    const poll = await getDraft(WORKSPACE_ID, DEMO_DRAFT_ID);
    expect(poll.published_digest ?? null).toBeNull();
    // The idempotent replay resolves the check and commits the publish.
    const second = await publishDraft(WORKSPACE_ID, DEMO_DRAFT_ID, revision7.revisionHash, "key-pending");
    expect(second).toEqual({ outcome: "published", revision: 8, releaseDigest: RELEASE_DIGEST });
    const committed = await getDraft(WORKSPACE_ID, DEMO_DRAFT_ID);
    expect(committed.published_digest).toBe(RELEASE_DIGEST);
  });

  it("rejects a publish when a piece no longer resolves, naming it", async () => {
    const withLegacy = structuredClone(revision7);
    withLegacy.base = { ...withLegacy.base, subAgents: [{ kind: "subAgent", name: "legacy-runner", digest: DIGEST_LEGACY_RUNNER }] };
    const rev = await saveRevision(WORKSPACE_ID, DEMO_DRAFT_ID, { name: withLegacy.name, base: withLegacy.base, values: withLegacy.values });
    await expect(publishDraft(WORKSPACE_ID, DEMO_DRAFT_ID, rev.revisionHash, "key-failed")).rejects.toMatchObject({
      status: 409,
      piece: { name: "legacy-runner" },
    });
  });

  it("publishes clear drafts, landing the release digest on the draft", async () => {
    const clear = structuredClone(revision7);
    clear.base = { ...clear.base, skills: [], subAgents: [] };
    const rev = await saveRevision(WORKSPACE_ID, DEMO_DRAFT_ID, { name: clear.name, base: clear.base, values: clear.values });
    const res = await publishDraft(WORKSPACE_ID, DEMO_DRAFT_ID, rev.revisionHash, "key-pass");
    expect(res).toEqual({ outcome: "published", revision: rev.revision, releaseDigest: RELEASE_DIGEST });
    const doc = await getDraft(WORKSPACE_ID, DEMO_DRAFT_ID);
    expect(doc.published_digest).toMatch(/^sha256:[a-f0-9]{64}$/);
  });

  it("serves full revision bodies for the diff view", async () => {
    const history = await listRevisions(WORKSPACE_ID, DEMO_DRAFT_ID);
    expect(history.items.length).toBeGreaterThanOrEqual(4);
    expect(history.items[0].pieces.length).toBeGreaterThan(0);
    expect(history.items[0].base.instructions.inline).toBeTruthy();
    const first = await getRevision(WORKSPACE_ID, DEMO_DRAFT_ID, 6);
    expect(first.revisionHash).toBe(REVISION_HASH_6);
  });

  it("lists eval sets, creates one, and publishes a new frozen version", async () => {
    const before = await listEvalSets(WORKSPACE_ID);
    expect(before.items.some((s) => s.id === "33333333-3333-7333-8333-333333333333")).toBe(true);
    const created = await createEvalSet(WORKSPACE_ID, {
      name: "new-set",
      graders: [{ id: "exact-match" }],
      cases: [{ caseId: "c1", dataClass: "internal", inputs: [{ role: "user", content: "hi" }] }],
    });
    expect(created.version).toBe(1);
    expect(created.status).toBe("draft");
    const published = await publishEvalSetVersion(WORKSPACE_ID, created.setId, {
      name: "new-set",
      graders: [{ id: "exact-match" }],
      cases: [{ caseId: "c1", dataClass: "internal", inputs: [{ role: "user", content: "hi" }] }],
    });
    expect(published.version).toBe(2);
    expect(published.status).toBe("published");
  });

  it("validates and revisions YAML workflow drafts", async () => {
    const yaml = "name: demo\nspec:\n  steps: []\n";
    expect(await validateWorkflowText(WORKSPACE_ID, yaml, "application/yaml")).toEqual({ valid: true });
    const first = await createWorkflowText(WORKSPACE_ID, yaml, "application/yaml");
    expect(first.revision).toBe(1);
    const changed = await createWorkflowText(WORKSPACE_ID, "name: demo\nspec:\n  maxDuration: 5m\n", "application/yaml");
    expect(changed.revision).toBe(2);
    await expect(validateWorkflowText(WORKSPACE_ID, "just: a scalar", "application/yaml")).rejects.toMatchObject({
      status: 422,
    });
  });

  it("lists, submits, cancels, and pages run results", async () => {
    const listed = await listRuns(WORKSPACE_ID);
    expect(listed.items.some((r) => r.id === "44444444-4444-7444-8444-444444444444")).toBe(true);
    const results = await listRunResults(WORKSPACE_ID, "44444444-4444-7444-8444-444444444444");
    expect(results.items[0].passed).toBe(true);
    const accepted = await submitRun(WORKSPACE_ID, {
      candidate: { draftRevision: REVISION_HASH_6 },
      evalSet: { id: "33333333-3333-7333-8333-333333333333", version: 1 },
      graders: ["exact-match"],
      ackSensitiveCases: false,
    });
    expect(accepted.status).toBe("queued");
    const cancelled = await cancelRun(WORKSPACE_ID, accepted.runId);
    expect(cancelled.status).toBe("cancelled");
  });

  it("rejects unauthenticated calls", async () => {
    setAccessToken(null);
    await expect(getWhoami()).rejects.toMatchObject({ status: 401 });
    setAccessToken("test-token");
  });
});
