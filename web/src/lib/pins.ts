import type { ArtifactKind } from "../api/types.js";
import { DIGEST_PATTERN, EXTERNAL_SENTINEL } from "./digest.js";

// Client-side mirror of the server's pin validation, for display only: the
// server rejects invalid pins authoritatively on save, and this mirror must
// never be treated as the enforcement point.

export function pinError(kind: ArtifactKind, digest: string): string | null {
  if (digest === EXTERNAL_SENTINEL) {
    if (kind !== "tool") {
      return `the ${EXTERNAL_SENTINEL} sentinel is only valid for tool referrals`;
    }
    return null;
  }
  if (!DIGEST_PATTERN.test(digest)) {
    return `not a digest pin (expected sha256:[a-f0-9]{64}): "${digest}" — floating tags are rejected at composition time`;
  }
  return null;
}

export interface PinnableRef {
  kind: ArtifactKind;
  name: string;
  digest: string;
}

// First invalid pin wins, with the piece named — mirroring how the server's
// rejection names the offending piece.
export function firstPinError(refs: PinnableRef[]): { ref: PinnableRef; error: string } | null {
  for (const ref of refs) {
    const error = pinError(ref.kind, ref.digest);
    if (error) return { ref, error };
  }
  return null;
}
