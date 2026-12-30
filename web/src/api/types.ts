// Served shapes conformed to the ratified Studio API spec (api/openapi.yaml,
// contract C13). The catalog rows are normalized from the Registry C2/C3
// shape relayed verbatim by the API (see normalizeCatalogResponse in studio.ts).

export type Digest = `sha256:${string}`;

export type ArtifactKind = "tool" | "mcp" | "skill" | "prompt" | "subAgent";

export type PolicyState = "clear" | "pending";

// Registry may grow curation/cosign labels beyond the initial set; unknown
// strings are rendered verbatim rather than dropped.
export type Curation =
  | "community"
  | "reviewed"
  | "verified"
  | "featured"
  | "none"
  | (string & {});

export type CosignStatus =
  | "verified"
  | "unsigned"
  | "untrusted"
  | "error"
  | "none"
  | (string & {});

export type DraftStatus = "draft" | "ready" | "publishing" | "published" | "failed";

// A resolved referral: the Registry referral schema with the version
// replaced by the resolved digest. Used for both the definition's referral
// lists and a revision's pieces; resolution members are server-filled.
// source_referral carries the original referral string (tool provenance
// rides there alongside the sha256:external sentinel).
export interface ReferralPiece {
  kind: ArtifactKind;
  name: string;
  digest: Digest;
  resolved_at?: string;
  policy_state?: PolicyState;
  source_referral?: string;
}

export interface ModelProfile {
  ref: { kind: "prompt"; name: string; digest: Digest };
}

// Exactly-one instructions source, inline text; hashed at finalize.
export interface Instructions {
  inline: string;
}

export interface DraftBase {
  modelProfile: ModelProfile;
  instructions: Instructions;
  tools: ReferralPiece[];
  skills: ReferralPiece[];
  prompts: ReferralPiece[];
  subAgents: ReferralPiece[];
}

// Values carry plain-data candidates only. "plain:" entries hold literal
// scalars; "secretKeyRef:<path>" entries are references the server never
// resolves and the sandbox never receives. The wire type is open
// (additionalProperties), the editor authors strings only.
export type DraftValues = Record<string, string>;

export interface EvalSetRef {
  id: string;
  version: number;
}

// Immutable and content-addressed; the hash covers base + values + pieces.
export interface RevisionBody {
  schemaVersion: 1;
  name: string;
  base: DraftBase;
  values: DraftValues;
  revision: number;
  revisionHash: Digest;
  pieces: ReferralPiece[];
  created_by?: string;
  created_at?: string;
}

export interface Draft {
  id: string;
  workspace_id: string;
  project_id: string | null;
  name: string;
  status: DraftStatus;
  revision: number;
  revision_hash: Digest;
  published_digest?: Digest | null;
  eval_set_refs: EvalSetRef[];
  created_at?: string;
  updated_at?: string;
}

export interface Principal {
  type: string;
  id: string;
  displayName?: string;
  email?: string;
}

export interface RoleRef {
  name?: string;
  customRoleId?: string;
}

export interface RoleBinding {
  id?: string;
  scope: string;
  workspace?: string;
  workspaceId?: string;
  project?: string;
  role: RoleRef;
  subject: { type: string; id: string };
  createdAt?: string;
}

export interface Whoami {
  principal: Principal;
  bindings: RoleBinding[];
}

export interface CatalogVersion {
  version: string;
  digest: Digest;
  policy_state: PolicyState;
}

export interface CatalogEntry {
  id: string;
  kind: ArtifactKind;
  name: string;
  workspaceId: string;
  description?: string;
  deprecated?: boolean;
  latest?: CatalogVersion;
  curation?: Curation;
  cosign_status?: CosignStatus;
}

export interface CatalogResponse {
  items: CatalogEntry[];
  nextCursor?: string | null;
}

export interface SessionTokens {
  accessToken: string;
  expiresAt: string;
}

// 201 publish body: committed synchronously through Core; the release
// digest is written onto the draft (published_digest).
export interface PublishOutcome {
  outcome: "published";
  revision: number;
  releaseDigest?: Digest;
}

// 202 publish body: a referral's gate policy check is still pending; poll
// the draft for the outcome.
export interface PublishPending {
  status: "pending";
}

export type PublishResponse = PublishOutcome | PublishPending;

export interface ProblemPiece {
  kind?: string;
  name?: string;
  digest?: string;
  reason?: string;
}

export interface ProblemBody {
  type: string;
  title: string;
  status: number;
  detail?: string;
  requestId?: string;
  // Extension member on studio-pin-invalid and studio-not-publishable.
  piece?: ProblemPiece;
  // Type-specific payload (field-level entries for studio-manifest-invalid).
  details?: unknown;
}

export interface GraderConfig {
  id: string;
  config?: Record<string, unknown>;
}

export interface CaseInput {
  role: string;
  content: string;
}

export interface Assertion {
  graderId: string;
  config?: Record<string, unknown>;
}

export interface EvalCase {
  caseId: string;
  dataClass: "public" | "internal" | "sensitive";
  inputs: CaseInput[];
  context?: { mcpFixtures?: string[]; notes?: string };
  expected?: { referenceAnswer?: string; assertions?: Assertion[] };
  tags?: string[];
}

export interface EvalSetInput {
  name: string;
  graders?: GraderConfig[];
  cases: EvalCase[];
  metadata?: { createdBy?: string; redactionRuleset?: number };
}

export interface EvalSet {
  id: string;
  workspace_id: string;
  name: string;
  latest_version: number;
  status: string;
  graders?: GraderConfig[];
  created_by?: string;
  created_at: string;
  updated_at: string;
}

export interface EvalSetVersion {
  setId: string;
  version: number;
  status: string;
  graders?: GraderConfig[];
  cases: EvalCase[];
  metadata?: { createdBy?: string; redactionRuleset?: number };
  published_at: string | null;
}

export interface WorkflowDraft {
  id: string;
  workspace_id: string;
  name: string;
  revision: number;
  revisionHash: Digest;
  spec: Record<string, unknown>;
  created_at: string;
  updated_at: string;
}

export interface ValidationEntry {
  code?: string;
  pointer?: string;
  message?: string;
}

export interface RunManifest {
  candidate?: { kind?: string; ref?: string };
  baseline?: { kind?: string; ref?: string };
  evalSet?: { id: string; version: number };
  [key: string]: unknown;
}

export interface SandboxCondition {
  type: string;
  status: string;
  reason?: string;
}

export interface Run {
  id: string;
  workspace_id: string;
  manifest: RunManifest;
  candidate_ref: string;
  baseline_ref?: string | null;
  status: string;
  failure_modifier: string;
  incomplete: boolean;
  sandbox_ref?: string;
  sandbox_conditions: SandboxCondition[];
  applied_budget?: unknown;
  score?: { passRate: number; perGrader: Record<string, number> };
  created_by?: string;
  created_at: string;
  started_at: string | null;
  ended_at: string | null;
}

export interface RunResult {
  caseId: string;
  graderId: string;
  attempt?: number;
  score: number;
  passed: boolean;
  reason?: string;
  latencyMs?: number;
  tokenUsage?: unknown;
  costMicros?: number;
  recordedAt: string;
}

export interface TranscriptEntry {
  seq: number;
  role: string;
  bodyRedacted: string;
  charCount: number;
  truncated: boolean;
}

export interface Transcript {
  runId: string;
  caseId: string;
  redactionRuleset: number;
  entries: TranscriptEntry[];
}
