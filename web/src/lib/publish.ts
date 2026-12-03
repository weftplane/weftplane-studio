import { Problem } from "../api/client.js";
import type { PublishResponse } from "../api/types.js";

// The publish dialog renders outcomes verbatim — the strings below are
// passed through from the server, never recomputed client-side.
export interface PublishDisplay {
  // Raw server token: "published" (201) or "pending" (202); "failed" is
  // synthesized from a problem response, with the failing piece named on it.
  outcome: string | null;
  pending: boolean;
  failed: boolean;
  revision?: number;
  piece?: string;
  detail?: string;
}

export const PENDING_DISPLAY: PublishDisplay = { outcome: null, pending: true, failed: false };

export function displayPublishOutcome(res: PublishResponse): PublishDisplay {
  if ("status" in res) {
    return { ...PENDING_DISPLAY, detail: "A referral's policy check is still pending; poll the draft." };
  }
  if ("outcome" in res && res.outcome === "published") {
    return { outcome: res.outcome, pending: false, failed: false, revision: res.revision };
  }
  // Unknown shape: surface it rather than guessing an outcome.
  return { outcome: "failed", pending: false, failed: true, detail: "unrecognized publish response" };
}

export function displayPublishProblem(problem: Problem): PublishDisplay {
  return {
    outcome: "failed",
    pending: false,
    failed: true,
    piece: problem.piece?.name ?? parsePiece(problem.detail),
    detail: problem.detail ?? problem.title,
  };
}

function parsePiece(detail?: string): string | undefined {
  if (!detail) return undefined;
  const m = detail.match(/\bpiece ([\w.-]+)\b/);
  return m?.[1];
}
