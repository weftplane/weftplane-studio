import { api } from "./client.js";
import type {
  ArtifactKind,
  CatalogResponse,
  Digest,
  Draft,
  DraftBase,
  DraftValues,
  PublishResponse,
  RevisionBody,
  Whoami,
} from "./types.js";

const base = (ws: string) => `/v1/workspaces/${encodeURIComponent(ws)}`;

export function getWhoami(): Promise<Whoami> {
  return api<Whoami>("/whoami", { noAuthRetry: true });
}

export function listCatalog(ws: string, kind?: ArtifactKind): Promise<CatalogResponse> {
  const q = kind ? `?kind=${encodeURIComponent(kind)}` : "";
  return api<CatalogResponse>(`${base(ws)}/catalog${q}`);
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
