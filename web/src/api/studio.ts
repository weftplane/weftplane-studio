import { api } from "./client.js";
import type {
  ArtifactKind,
  CatalogEntry,
  CatalogResponse,
  CatalogVersion,
  CosignStatus,
  Curation,
  Digest,
  Draft,
  DraftBase,
  DraftValues,
  PolicyState,
  PublishResponse,
  RevisionBody,
  Whoami,
} from "./types.js";

const base = (ws: string) => `/v1/workspaces/${encodeURIComponent(ws)}`;

export function getWhoami(): Promise<Whoami> {
  return api<Whoami>("/v1/whoami", { noAuthRetry: true });
}

const ARTIFACT_KINDS: ReadonlySet<string> = new Set(["tool", "mcp", "skill", "prompt", "subAgent"]);

// Registry uses "agent" for Studio's "subAgent"; reject unknown types so a
// bad relay row cannot reach kind-exhaustive UI code.
export function normalizeCatalogKind(raw: unknown): ArtifactKind | null {
  if (typeof raw !== "string") return null;
  const kind = raw === "agent" ? "subAgent" : raw;
  return ARTIFACT_KINDS.has(kind) ? (kind as ArtifactKind) : null;
}

function asRecord(value: unknown): Record<string, unknown> | null {
  return value !== null && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : null;
}

function asString(value: unknown): string | undefined {
  return typeof value === "string" ? value : undefined;
}

// Unknown policy states are flagged (pending) rather than displayed as clear.
export function normalizePolicyState(raw: unknown): PolicyState {
  return raw === "clear" || raw === "pending" ? raw : "pending";
}

export function normalizeCatalogEntry(raw: unknown): CatalogEntry | null {
  const r = asRecord(raw);
  if (!r) return null;
  const kind = normalizeCatalogKind(r.type ?? r.kind);
  if (!kind) return null;
  const id = asString(r.id);
  const name = asString(r.name);
  if (!id || !name) return null;

  const rawLatest = asRecord(r.latest);
  let latest: CatalogVersion | undefined;
  if (rawLatest) {
    latest = {
      version: asString(rawLatest.version) ?? "",
      digest: (asString(rawLatest.digest) ?? "") as Digest,
      policy_state: normalizePolicyState(rawLatest.policyState ?? rawLatest.policy_state),
    };
  }

  const entry: CatalogEntry = {
    id,
    kind,
    name,
    workspaceId: asString(r.workspaceId) ?? asString(r.workspace_id) ?? "",
  };
  const description = asString(r.description);
  if (description !== undefined) entry.description = description;
  if (typeof r.deprecated === "boolean") entry.deprecated = r.deprecated;
  if (latest !== undefined) entry.latest = latest;
  const curation = asString(r.curation);
  if (curation !== undefined) entry.curation = curation as Curation;
  const cosign = r.cosignStatus ?? r.cosign_status;
  if (typeof cosign === "string") entry.cosign_status = cosign as CosignStatus;
  return entry;
}

// Accepts the Registry browse page ({results, facets, nextCursor}) relayed
// verbatim by Studio as well as the legacy UI shape ({items, nextCursor}).
export function normalizeCatalogResponse(raw: unknown): CatalogResponse {
  const doc = asRecord(raw);
  const page = Array.isArray(doc?.results)
    ? doc.results
    : Array.isArray(doc?.items)
      ? doc.items
      : [];
  const items: CatalogEntry[] = [];
  for (const rawEntry of page) {
    const entry = normalizeCatalogEntry(rawEntry);
    if (entry) items.push(entry);
  }
  const cursor = doc?.nextCursor;
  return { items, nextCursor: typeof cursor === "string" ? cursor : null };
}

export async function listCatalog(ws: string, kind?: ArtifactKind): Promise<CatalogResponse> {
  const q = kind ? `?kind=${encodeURIComponent(kind)}` : "";
  const raw = await api<unknown>(`${base(ws)}/catalog${q}`);
  return normalizeCatalogResponse(raw);
}

export function listDrafts(ws: string): Promise<{ items: Draft[] }> {
  return api(`${base(ws)}/drafts`);
}

export function createDraft(
  ws: string,
  body: { name: string; base: DraftBase; values: DraftValues },
): Promise<Draft> {
  return api<Draft>(`${base(ws)}/drafts`, { method: "POST", body });
}

export function getDraft(ws: string, id: string): Promise<Draft> {
  return api<Draft>(`${base(ws)}/drafts/${encodeURIComponent(id)}`);
}

// Every save forks a new immutable revision; a stale base is a 409 conflict.
export function saveRevision(
  ws: string,
  id: string,
  body: { name: string; base: DraftBase; values: DraftValues },
): Promise<RevisionBody> {
  return api<RevisionBody>(`${base(ws)}/drafts/${encodeURIComponent(id)}/revisions`, { method: "POST", body });
}

// The history list carries full revision bodies, not summaries.
export function listRevisions(ws: string, id: string): Promise<{ items: RevisionBody[] }> {
  return api(`${base(ws)}/drafts/${encodeURIComponent(id)}/revisions`);
}

export function getRevision(ws: string, id: string, revision: number): Promise<RevisionBody> {
  return api<RevisionBody>(`${base(ws)}/drafts/${encodeURIComponent(id)}/revisions/${revision}`);
}

// Re-checking a pending pre-check re-POSTs with the same idempotency key,
// which maps to the same publish.
export function publishDraft(
  ws: string,
  id: string,
  revisionHash: Digest,
  idempotencyKey: string,
): Promise<PublishResponse> {
  return api<PublishResponse>(`${base(ws)}/drafts/${encodeURIComponent(id)}/publish`, {
    method: "POST",
    body: { revisionHash },
    idempotencyKey,
  });
}
