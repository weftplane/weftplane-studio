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

interface MockState {
  drafts: Map<string, Draft>;
  revisions: RevisionBody[];
  // Per-draft publish attempts: a pending policy check resolves on a later
  // replay of the same publish, mirroring the poll-the-draft contract.
  publishAttempts: Map<string, number>;
}

const state: MockState = {
  drafts: new Map([[DEMO_DRAFT_ID, structuredClone(demoDraft)]]),
  revisions: [structuredClone(revision6), structuredClone(revision7)],
  publishAttempts: new Map(),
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
    return json({ outcome: "published", revision: draft.revision }, 201);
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
