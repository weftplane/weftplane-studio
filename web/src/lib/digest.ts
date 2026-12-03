import type { Digest } from "../api/types.js";

export const DIGEST_PATTERN = /^sha256:[a-f0-9]{64}$/;

// Out-of-catalog tools carry the sentinel instead of a catalog digest; the
// policy and registry layers adjudicate it at publish time.
export const EXTERNAL_SENTINEL = "sha256:external" as const;

export function isDigest(value: string): value is Digest {
  return DIGEST_PATTERN.test(value);
}
