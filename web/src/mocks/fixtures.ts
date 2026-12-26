import type { CatalogEntry, Digest, Draft, RevisionBody } from "../api/types.js";

// Fixed 64-hex constants standing in for real artifact digests.
const hex = (pattern: string): Digest => `sha256:${pattern.repeat(16)}`;

export const DIGEST_TRIAGE = hex("0c3d");
export const DIGEST_WRITEUP = hex("77ab");
export const DIGEST_PROFILE = hex("9f1c");
export const DIGEST_K8S_MCP = hex("1a2b");
export const DIGEST_K8S_LOGS = hex("3c4d");
export const DIGEST_LEGACY_RUNNER = hex("dead");
export const REVISION_HASH_7 = hex("c41e");
export const REVISION_HASH_6 = hex("c41d");
export const RELEASE_DIGEST = hex("feed");

export const WORKSPACE = "acme";
export const WORKSPACE_ID = "11111111-1111-7111-8111-111111111111";
export const DEMO_DRAFT_ID = "22222222-2222-7222-8222-222222222222";

export const catalogEntries: CatalogEntry[] = [
  {
    id: "c-triage-system",
    kind: "prompt",
    name: "triage-system",
    workspaceId: WORKSPACE_ID,
    description: "System prompt for incident triage.",
    latest: { version: "2.0.1", digest: DIGEST_TRIAGE, policy_state: "clear" },
    curation: "verified",
    cosign_status: "verified",
  },
  {
    id: "c-sre-profile",
    kind: "prompt",
    name: "sre-profile",
    workspaceId: WORKSPACE_ID,
    description: "Model profile prompt for SRE assistants.",
    latest: { version: "1.0.0", digest: DIGEST_PROFILE, policy_state: "clear" },
    curation: "verified",
    cosign_status: "verified",
  },
  {
    id: "c-incident-writeup",
    kind: "skill",
    name: "incident-writeup",
    workspaceId: WORKSPACE_ID,
    description: "Writes the post-incident summary from a timeline.",
    latest: { version: "0.9.0", digest: DIGEST_WRITEUP, policy_state: "pending" },
    curation: "reviewed",
    cosign_status: "verified",
  },
  {
    id: "c-kubernetes-mcp",
    kind: "mcp",
    name: "kubernetes-mcp",
    workspaceId: WORKSPACE_ID,
    description: "MCP server exposing read-only cluster queries.",
    latest: { version: "1.4.2", digest: DIGEST_K8S_MCP, policy_state: "clear" },
    curation: "reviewed",
    cosign_status: "verified",
  },
  {
    id: "c-kubernetes-logs",
    kind: "tool",
    name: "kubernetes-logs",
    workspaceId: WORKSPACE_ID,
    description: "Out-of-catalog log fetcher; resolved via the external sentinel.",
    latest: { version: "2.1.0", digest: DIGEST_K8S_LOGS, policy_state: "clear" },
    curation: "community",
    cosign_status: "unsigned",
  },
  {
    id: "c-legacy-runner",
    kind: "subAgent",
    name: "legacy-runner",
    workspaceId: WORKSPACE_ID,
    description: "Unmaintained sub-agent; publish-time checks reject it.",
    latest: { version: "0.3.0", digest: DIGEST_LEGACY_RUNNER, policy_state: "clear" },
    curation: "community",
    cosign_status: "error",
  },
];

// The worked revision example: a three-piece composed agent (tool + skill +
// prompt). The tool rides the sha256:external sentinel with its provenance
// in source_referral.
export const revision7: RevisionBody = {
  schemaVersion: 1,
  name: "sre-triage",
  base: {
    modelProfile: { ref: { kind: "prompt", name: "sre-profile", digest: DIGEST_PROFILE } },
    instructions: {
      inline:
        "You are an SRE triage assistant. Classify the incident, gather the relevant logs, and propose a rollback plan.",
    },
    tools: [
      {
        kind: "tool",
        name: "kubernetes-logs",
        digest: "sha256:external",
        source_referral: "https://github.com/org/repo@v2.1.0",
      },
    ],
    skills: [{ kind: "skill", name: "incident-writeup", digest: DIGEST_WRITEUP }],
    prompts: [{ kind: "prompt", name: "triage-system", digest: DIGEST_TRIAGE }],
    subAgents: [],
  },
  values: { logLevel: "plain:info", apiKey: "secretKeyRef:provider-credentials/key" },
  revision: 7,
  revisionHash: REVISION_HASH_7,
  pieces: [
    {
      kind: "tool",
      name: "kubernetes-logs",
      digest: "sha256:external",
      resolved_at: "2026-11-17T10:12:00Z",
      policy_state: "clear",
      source_referral: "https://github.com/org/repo@v2.1.0",
    },
    {
      kind: "skill",
      name: "incident-writeup",
      digest: DIGEST_WRITEUP,
      resolved_at: "2026-11-17T10:12:00Z",
      policy_state: "pending",
    },
    {
      kind: "prompt",
      name: "triage-system",
      digest: DIGEST_TRIAGE,
      resolved_at: "2026-11-17T10:12:00Z",
      policy_state: "clear",
    },
  ],
  created_by: "u-ada",
  created_at: "2026-11-17T10:12:00Z",
};

export const revision6: RevisionBody = {
  ...revision7,
  revision: 6,
  revisionHash: REVISION_HASH_6,
  created_at: "2026-11-16T09:00:00Z",
  base: {
    ...revision7.base,
    instructions: { inline: "You are an SRE triage assistant (earlier draft wording)." },
  },
};

// The Draft record carries no definition members — those live in the
// revision bodies above and are fetched separately.
export const demoDraft: Draft = {
  id: DEMO_DRAFT_ID,
  workspace_id: WORKSPACE_ID,
  project_id: "p-sre",
  name: "sre-triage",
  status: "ready",
  revision: 7,
  revision_hash: REVISION_HASH_7,
  published_digest: null,
  eval_set_refs: [{ id: "es-sre-regression", version: 3 }],
  created_at: "2026-11-16T09:00:00Z",
  updated_at: "2026-11-17T10:12:00Z",
};
