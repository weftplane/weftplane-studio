import {
  DEMO_DRAFT_ID,
  WORKSPACE,
  WORKSPACE_ID,
  catalogEntries,
  demoDraft,
  revision6,
  revision7,
  RELEASE_DIGEST,
} from "./fixtures.js";
import type { CatalogEntry, Digest, Draft, ProblemPiece, ReferralPiece, RevisionBody } from "../api/types.js";
import { canonicalJson } from "../lib/diff.js";
import { pinError } from "../lib/pins.js";

interface MockEvalSet {
  id: string;
  workspace_id: string;
  name: string;
  latest_version: number;
  status: string;
  graders?: unknown[];
  created_by?: string;
  created_at: string;
  updated_at: string;
}

interface MockEvalVersion {
  setId: string;
  version: number;
  status: string;
  graders?: unknown[];
  cases: unknown[];
  metadata?: { createdBy?: string; redactionRuleset?: number };
  published_at: string | null;
}

interface MockWorkflow {
  id: string;
  workspace_id: string;
  name: string;
  revision: number;
  revisionHash: Digest;
  spec: Record<string, unknown>;
  created_at: string;
  updated_at: string;
}

interface MockRun {
  id: string;
  workspace_id: string;
  manifest: Record<string, unknown>;
  candidate_ref: string;
  baseline_ref: string | null;
  status: string;
  failure_modifier: string;
  incomplete: boolean;
  sandbox_ref?: string;
  sandbox_conditions: Array<{ type: string; status: string; reason?: string }>;
  score?: { passRate: number; perGrader: Record<string, number> };
  created_by?: string;
  created_at: string;
  started_at: string | null;
  ended_at: string | null;
}

interface MockState {
  drafts: Map<string, Draft>;
  revisions: RevisionBody[];
  // Per-draft publish attempts: a pending policy check resolves on a later
  // replay of the same publish, mirroring the poll-the-draft contract.
  publishAttempts: Map<string, number>;
  evalSets: MockEvalSet[];
  evalVersions: MockEvalVersion[];
  workflows: MockWorkflow[];
  workflowHash: Map<string, string>;
  runs: MockRun[];
  runResults: Map<string, Array<Record<string, unknown>>>;
  transcripts: Map<string, Record<string, unknown>>;
}

const MOCK_EVAL_SET_ID = "33333333-3333-7333-8333-333333333333";
const MOCK_RUN_ID = "44444444-4444-7444-8444-444444444444";

const state: MockState = {
  drafts: new Map([[DEMO_DRAFT_ID, structuredClone(demoDraft)]]),
  revisions: [structuredClone(revision6), structuredClone(revision7)],
  publishAttempts: new Map(),
  evalSets: [
    {
      id: MOCK_EVAL_SET_ID,
      workspace_id: WORKSPACE_ID,
      name: "incident-triage-smoke",
      latest_version: 1,
      status: "published",
      graders: [{ id: "exact-match" }],
      created_by: "u-ada",
      created_at: "2026-11-02T00:00:00Z",
      updated_at: "2026-11-02T00:00:00Z",
    },
  ],
  evalVersions: [
    {
      setId: MOCK_EVAL_SET_ID,
      version: 1,
      status: "published",
      graders: [{ id: "exact-match" }],
      cases: [
        {
          caseId: "case-1",
          dataClass: "internal",
          inputs: [{ role: "user", content: "Summarize the incident." }],
          expected: { referenceAnswer: "A concise summary." },
        },
      ],
      metadata: { createdBy: "u-ada", redactionRuleset: 1 },
      published_at: "2026-11-02T00:00:00Z",
    },
  ],
  workflows: [],
  workflowHash: new Map(),
  runs: [
    {
      id: MOCK_RUN_ID,
      workspace_id: WORKSPACE_ID,
      manifest: {
        candidate: { draftRevision: revision7.revisionHash },
        evalSet: { id: MOCK_EVAL_SET_ID, version: 1 },
        graders: ["exact-match"],
      },
      candidate_ref: revision7.revisionHash,
      baseline_ref: null,
      status: "succeeded",
      failure_modifier: "none",
      incomplete: false,
      sandbox_conditions: [],
      score: { passRate: 1, perGrader: { "exact-match": 1 } },
      created_by: "u-ada",
      created_at: "2026-11-03T00:00:00Z",
      started_at: "2026-11-03T00:00:01Z",
      ended_at: "2026-11-03T00:00:09Z",
    },
  ],
  runResults: new Map([
    [
      MOCK_RUN_ID,
      [
        {
          caseId: "case-1",
          graderId: "exact-match",
          attempt: 1,
          score: 1,
          passed: true,
          reason: "matched",
          latencyMs: 120,
          recordedAt: "2026-11-03T00:00:05Z",
        },
      ],
    ],
  ]),
  transcripts: new Map([
    [
      `${MOCK_RUN_ID}\x00case-1`,
      {
        runId: MOCK_RUN_ID,
        caseId: "case-1",
        redactionRuleset: 1,
        entries: [
          { seq: 0, role: "user", bodyRedacted: "Summarize the incident.", charCount: 24, truncated: false },
          { seq: 1, role: "assistant", bodyRedacted: "A concise summary.", charCount: 19, truncated: false },
        ],
      },
    ],
  ]),
};

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json", "x-request-id": "mock-request" },
  });
}

function problem(status: number, type: string, title: string, detail?: string, piece?: ProblemPiece): Response {
  return json({ type, title, status, detail, piece }, status);
}

function bearerOf(init?: RequestInit): string | null {
  const h = init?.headers;
  if (!h) return null;
  if (h instanceof Headers) return h.get("authorization");
  return (h as Record<string, string>).authorization ?? null;
}

function bodyOf(init?: RequestInit): Record<string, unknown> {
  try {
    return JSON.parse(typeof init?.body === "string" ? init.body : "{}") as Record<string, unknown>;
  } catch {
    return {};
  }
}

function referralsOf(base: Record<string, unknown> | undefined): ReferralPiece[] {
  if (!base) return [];
  const keys = ["tools", "skills", "prompts", "subAgents"];
  return keys.flatMap((k) => (Array.isArray(base[k]) ? (base[k] as ReferralPiece[]) : []));
}

async function sha256Hex(value: string): Promise<string> {
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(value));
  return [...new Uint8Array(digest)].map((b) => b.toString(16).padStart(2, "0")).join("");
}

type WorkflowParse = { name: string; spec: Record<string, unknown> } | { code: string; pointer: string; message: string };

// Mirrors the server's JSON-or-YAML acceptance closely enough for demos:
// both forms are parsed and structural validation errors are surfaced.
function parseWorkflowDraft(raw: string): WorkflowParse {
  const text = raw.trim();
  if (text === "") return { code: "workflow-invalid", pointer: "", message: "workflow draft is empty" };
  if (text.startsWith("{")) {
    let obj: unknown;
    try {
      obj = JSON.parse(text);
    } catch {
      return { code: "workflow-invalid", pointer: "", message: "workflow draft must be a JSON or YAML object" };
    }
    if (!obj || typeof obj !== "object" || Array.isArray(obj)) {
      return { code: "workflow-invalid", pointer: "", message: "workflow draft must be a JSON or YAML object" };
    }
    const rec = obj as Record<string, unknown>;
    if (typeof rec.name !== "string" || rec.name === "") {
      return { code: "workflow-invalid", pointer: "/name", message: "name is required" };
    }
    if (!rec.spec || typeof rec.spec !== "object" || Array.isArray(rec.spec)) {
      return { code: "workflow-invalid", pointer: "/spec", message: "spec is required" };
    }
    return { name: rec.name, spec: rec.spec as Record<string, unknown> };
  }
  const nameMatch = /^name:\s*(\S.*)$/m.exec(text);
  if (!nameMatch) return { code: "workflow-invalid", pointer: "/name", message: "name is required" };
  if (!/^spec:\s*$/m.test(text)) {
    return { code: "workflow-invalid", pointer: "/spec", message: "spec is required" };
  }
  return { name: nameMatch[1].trim(), spec: { yaml: text.slice(text.indexOf("spec:")) } };
}

const UNAUTHENTICATED = () => problem(401, "https://weftplane.io/problems/unauthenticated", "Authentication required");

async function route(url: URL, method: string, init?: RequestInit): Promise<Response> {
  const pathname = url.pathname;
  if (pathname === "/auth/config") return json({ pickupEnabled: true });

  if (pathname === "/auth/login" && method === "POST") {
    const { token } = bodyOf(init);
    if (typeof token !== "string" || token.trim().length === 0) return UNAUTHENTICATED();
    return json({
      accessToken: "mock-core-access-token",
      expiresAt: new Date(Date.now() + 15 * 60_000).toISOString(),
    });
  }
  if (pathname === "/auth/logout" && method === "POST") return new Response(null, { status: 204 });

  if (!bearerOf(init)) return UNAUTHENTICATED();

  if (pathname === "/v1/whoami") {
    return json({
      principal: { type: "user", id: "u-ada", displayName: "Ada (mock session)" },
      bindings: [
        {
          id: "b1",
          scope: "workspace",
          workspace: WORKSPACE,
          workspaceId: WORKSPACE_ID,
          role: { name: "author" },
          subject: { type: "user", id: "u-ada" },
          createdAt: "2026-11-01T00:00:00Z",
        },
        {
          id: "b2",
          scope: "workspace",
          workspace: WORKSPACE,
          workspaceId: WORKSPACE_ID,
          role: { name: "publisher" },
          subject: { type: "user", id: "u-ada" },
          createdAt: "2026-11-01T00:00:00Z",
        },
      ],
    });
  }

  const wsMatch = /^\/v1\/workspaces\/([^/]+)(\/.*)?$/.exec(pathname);
  if (!wsMatch) return problem(404, "https://weftplane.io/problems/not-found", "Not found");
  const rest = wsMatch[2] ?? "";

  if (rest === "/catalog") {
    const kind = url.searchParams.get("kind");
    const entries = kind ? catalogEntries.filter((e) => e.kind === kind) : catalogEntries;
    return json({ results: entries.map(registryCatalogEntry), facets: {}, nextCursor: null });
  }

  if (rest === "/drafts" && method === "POST") {
    const { name, base, values } = bodyOf(init);
    const refs = referralsOf(base as Record<string, unknown>);
    for (const r of refs) {
      const err = pinError(r.kind, r.digest);
      if (err) {
        return problem(422, "https://weftplane.io/problems/studio-pin-invalid", "Pin validation failed", `${err} (piece ${r.name})`, {
          kind: r.kind,
          name: r.name,
          digest: r.digest,
          reason: err,
        });
      }
    }
    const pieces = resolvePieces(refs);
    const revisionHash: Digest = `sha256:${await sha256Hex(canonicalJson({ base, values, pieces }))}`;
    const id = crypto.randomUUID();
    const revBody: RevisionBody = {
      schemaVersion: 1,
      name: String(name ?? "untitled"),
      base: base as RevisionBody["base"],
      values: (values as RevisionBody["values"]) ?? {},
      revision: 1,
      revisionHash,
      pieces,
      created_by: "u-ada",
      created_at: new Date().toISOString(),
    };
    state.revisions.push(revBody);
    const draft: Draft = {
      id,
      workspace_id: WORKSPACE_ID,
      project_id: "p-sre",
      name: revBody.name,
      status: "ready",
      revision: 1,
      revision_hash: revisionHash,
      published_digest: null,
      eval_set_refs: [],
      created_at: revBody.created_at,
      updated_at: revBody.created_at,
    };
    state.drafts.set(id, draft);
    return json(draft, 201);
  }
  if (rest === "/drafts" && method === "GET") return json({ items: [...state.drafts.values()] });

  if (rest === "/eval-sets" && method === "GET") {
    return json({ items: state.evalSets });
  }
  if (rest === "/eval-sets" && method === "POST") {
    const input = bodyOf(init);
    const now = new Date().toISOString();
    const id = crypto.randomUUID();
    const cases = Array.isArray(input.cases) ? input.cases : [];
    const graders = Array.isArray(input.graders) ? input.graders : [];
    if (typeof input.name !== "string" || input.name === "" || cases.length === 0) {
      return problem(400, "https://weftplane.io/problems/invalid-input", "Eval set validation failed");
    }
    const set: MockEvalSet = {
      id,
      workspace_id: WORKSPACE_ID,
      name: input.name,
      latest_version: 1,
      status: "draft",
      graders: graders as unknown[],
      created_by: "u-ada",
      created_at: now,
      updated_at: now,
    };
    const version: MockEvalVersion = {
      setId: id,
      version: 1,
      status: "draft",
      graders: graders as unknown[],
      cases,
      metadata: { createdBy: "u-ada", redactionRuleset: 1 },
      published_at: null,
    };
    state.evalSets.push(set);
    state.evalVersions.push(version);
    return json(version, 201);
  }

  const evalSetMatch = /^\/eval-sets\/([^/]+)\/versions(?:\/(\d+))?$/.exec(rest);
  if (evalSetMatch) {
    const setId = decodeURIComponent(evalSetMatch[1]);
    const set = state.evalSets.find((s) => s.id === setId);
    if (!set) return problem(404, "https://weftplane.io/problems/not-found", "Eval set not found");
    if (method === "POST" && !evalSetMatch[2]) {
      const input = bodyOf(init);
      const cases = Array.isArray(input.cases) ? input.cases : [];
      if (typeof input.name !== "string" || input.name === "" || cases.length === 0) {
        return problem(400, "https://weftplane.io/problems/invalid-input", "Eval set validation failed");
      }
      const now = new Date().toISOString();
      const version: MockEvalVersion = {
        setId,
        version: set.latest_version + 1,
        status: "published",
        graders: Array.isArray(input.graders) ? (input.graders as unknown[]) : [],
        cases,
        metadata: { createdBy: "u-ada", redactionRuleset: 1 },
        published_at: now,
      };
      set.latest_version = version.version;
      set.status = "published";
      set.updated_at = now;
      state.evalVersions.push(version);
      return json(version, 201);
    }
    if (method === "GET" && evalSetMatch[2]) {
      const version = state.evalVersions.find(
        (v) => v.setId === setId && v.version === Number(evalSetMatch[2]),
      );
      return version
        ? json(version)
        : problem(404, "https://weftplane.io/problems/not-found", "Eval set version not found");
    }
  }

  if (rest === "/workflows" && method === "GET") return json({ items: state.workflows });
  if (rest === "/workflows/validate" && method === "POST") {
    const raw = typeof init?.body === "string" ? init.body : "";
    const parsed = parseWorkflowDraft(raw);
    if ("code" in parsed) {
      return json(
        {
          type: "https://weftplane.io/problems/studio-manifest-invalid",
          title: "Workflow validation failed",
          status: 422,
          details: [{ code: parsed.code, pointer: parsed.pointer, message: parsed.message }],
        },
        422,
      );
    }
    return json({ valid: true });
  }
  if (rest === "/workflows" && method === "POST") {
    const raw = typeof init?.body === "string" ? init.body : "";
    const parsed = parseWorkflowDraft(raw);
    if ("code" in parsed) {
      return json(
        {
          type: "https://weftplane.io/problems/studio-manifest-invalid",
          title: "Workflow validation failed",
          status: 422,
          details: [{ code: parsed.code, pointer: parsed.pointer, message: parsed.message }],
        },
        422,
      );
    }
    const now = new Date().toISOString();
    const hash: Digest = `sha256:${await sha256Hex(JSON.stringify({ name: parsed.name, spec: parsed.spec }))}`;
    const existing = state.workflows.find((w) => w.name === parsed.name);
    if (existing && state.workflowHash.get(existing.id) === hash) {
      return json(existing, 201);
    }
    const revision = existing ? existing.revision + 1 : 1;
    const workflow: MockWorkflow = {
      id: existing?.id ?? crypto.randomUUID(),
      workspace_id: WORKSPACE_ID,
      name: parsed.name,
      revision,
      revisionHash: hash,
      spec: parsed.spec,
      created_at: existing?.created_at ?? now,
      updated_at: now,
    };
    state.workflowHash.set(workflow.id, hash);
    if (existing) state.workflows = state.workflows.map((w) => (w.id === existing.id ? workflow : w));
    else state.workflows.push(workflow);
    return json(workflow, 201);
  }

  if (rest === "/runs" && method === "GET") return json({ items: state.runs });
  if (rest === "/runs" && method === "POST") {
    const manifest = bodyOf(init);
    if (!manifest.candidate || !manifest.evalSet || !Array.isArray(manifest.graders)) {
      return json(
        {
          type: "https://weftplane.io/problems/studio-manifest-invalid",
          title: "Manifest validation failed",
          status: 422,
          details: [{ pointer: "/candidate", message: "candidate is required" }],
        },
        422,
      );
    }
    const now = new Date().toISOString();
    const id = crypto.randomUUID();
    const candidate = manifest.candidate as Record<string, unknown>;
    const run: MockRun = {
      id,
      workspace_id: WORKSPACE_ID,
      manifest,
      candidate_ref: String(candidate.draftRevision ?? candidate.releaseDigest ?? ""),
      baseline_ref: null,
      status: "queued",
      failure_modifier: "none",
      incomplete: false,
      sandbox_conditions: [],
      created_by: "u-ada",
      created_at: now,
      started_at: null,
      ended_at: null,
    };
    state.runs.push(run);
    return json({ runId: id, status: "queued" }, 202);
  }

  const runMatch = /^\/runs\/([^/]+)(\/.*)?$/.exec(rest);
  if (runMatch) {
    const runId = decodeURIComponent(runMatch[1]);
    const run = state.runs.find((r) => r.id === runId);
    if (!run) return problem(404, "https://weftplane.io/problems/not-found", "Run not found");
    const sub = runMatch[2] ?? "";
    if (sub === "" && method === "GET") return json(run);
    if (sub === "/results" && method === "GET") return json({ items: state.runResults.get(runId) ?? [] });
    if (sub === "/cancel" && method === "POST") {
      if (["queued", "provisioning", "running", "finalizing"].includes(run.status)) {
        run.status = "cancelled";
        run.ended_at = new Date().toISOString();
      }
      return json(run);
    }
    const transcriptMatch = /^\/transcripts\/(.+)$/.exec(sub);
    if (transcriptMatch && method === "GET") {
      const doc = state.transcripts.get(`${runId}\x00${decodeURIComponent(transcriptMatch[1])}`);
      return doc ? json(doc) : problem(404, "https://weftplane.io/problems/not-found", "Transcript not found");
    }
  }

  const draftMatch = /^\/drafts\/([^/]+)(\/.*)?$/.exec(rest);
  if (!draftMatch) return problem(404, "https://weftplane.io/problems/not-found", "Not found");
  const draft = state.drafts.get(decodeURIComponent(draftMatch[1]));
  if (!draft) return problem(404, "https://weftplane.io/problems/not-found", "Draft not found");
  const sub = draftMatch[2] ?? "";

  if (sub === "" && method === "GET") return json(draft);

  if (sub === "/revisions" && method === "GET") {
    const items = state.revisions.filter((r) => r.name === draft.name).sort((a, b) => a.revision - b.revision);
    return json({ items });
  }

  const revMatch = /^\/revisions\/(\d+)$/.exec(sub);
  if (revMatch && method === "GET") {
    const rev = state.revisions.find((r) => r.name === draft.name && r.revision === Number(revMatch[1]));
    return rev ? json(rev) : problem(404, "https://weftplane.io/problems/not-found", "Revision not found");
  }

  if (sub === "/revisions" && method === "POST") {
    const { name, base, values } = bodyOf(init);
    const refs = referralsOf(base as Record<string, unknown>);
    for (const r of refs) {
      const err = pinError(r.kind, r.digest);
      if (err) {
        return problem(422, "https://weftplane.io/problems/studio-pin-invalid", "Pin validation failed", `${err} (piece ${r.name})`, {
          kind: r.kind,
          name: r.name,
          digest: r.digest,
          reason: err,
        });
      }
    }
    const pieces = resolvePieces(refs);
    const revisionHash: Digest = `sha256:${await sha256Hex(canonicalJson({ base, values, pieces }))}`;
    const revBody: RevisionBody = {
      schemaVersion: 1,
      name: String(name ?? draft.name),
      base: base as RevisionBody["base"],
      values: (values as RevisionBody["values"]) ?? {},
      revision: draft.revision + 1,
      revisionHash,
      pieces,
      created_by: "u-ada",
      created_at: new Date().toISOString(),
    };
    state.revisions.push(revBody);
    draft.revision = revBody.revision;
    draft.revision_hash = revisionHash;
    draft.status = "ready";
    draft.updated_at = revBody.created_at;
    return json(revBody, 201);
  }

  if (sub === "/publish" && method === "POST") {
    const current = state.revisions.find((r) => r.name === draft.name && r.revision === draft.revision);
    const unresolvable = current?.pieces.find((p) => p.name === "legacy-runner");
    if (unresolvable) {
      return problem(
        409,
        "https://weftplane.io/problems/studio-not-publishable",
        "Publish rejected",
        `piece ${unresolvable.name} no longer resolves (tombstoned since composition)`,
        {
          kind: unresolvable.kind,
          name: unresolvable.name,
          digest: unresolvable.digest,
          reason: "no longer resolves (tombstoned since composition)",
        },
      );
    }
    const attempts = (state.publishAttempts.get(draft.id) ?? 0) + 1;
    state.publishAttempts.set(draft.id, attempts);
    const pending = current?.pieces.filter((p) => p.policy_state === "pending") ?? [];
    if (pending.length > 0 && attempts === 1) {
      return json({ status: "pending" }, 202);
    }
    draft.status = "published";
    draft.published_digest = RELEASE_DIGEST;
    return json({ outcome: "published", revision: draft.revision, releaseDigest: RELEASE_DIGEST }, 201);
  }

  return problem(404, "https://weftplane.io/problems/not-found", "Not found");
}

// The mock relays the Registry C2/C3 browse shape (results/type/policyState/
// cosignStatus) just as the real API does; listCatalog normalizes it.
function registryCatalogEntry(e: CatalogEntry): Record<string, unknown> {
  return {
    id: e.id,
    type: e.kind === "subAgent" ? "agent" : e.kind,
    name: e.name,
    workspaceId: e.workspaceId,
    description: e.description,
    deprecated: e.deprecated ?? false,
    latest: e.latest
      ? { version: e.latest.version, digest: e.latest.digest, policyState: e.latest.policy_state }
      : undefined,
    curation: e.curation,
    cosignStatus: e.cosign_status,
  };
}

function resolvePieces(refs: ReferralPiece[]): ReferralPiece[] {
  return refs.map((r) => {
    const entry = catalogEntries.find((e) => e.name === r.name && e.kind === r.kind);
    return {
      kind: r.kind,
      name: r.name,
      // The referral's pin is carried through as-is; the sha256:external
      // sentinel is only valid for tools, enforced by pin validation above.
      digest: r.digest,
      resolved_at: new Date().toISOString(),
      policy_state: entry?.latest?.policy_state ?? "clear",
      source_referral: r.source_referral,
    };
  });
}

export function installMockFetch(): void {
  window.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), window.location.origin);
    try {
      return await route(url, (init?.method ?? "GET").toUpperCase(), init);
    } catch (err) {
      return json({ type: "mock-error", title: String(err), status: 500 }, 500);
    }
  };
}
