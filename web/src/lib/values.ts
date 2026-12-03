export const PLAIN_PREFIX = "plain:";

export const SECRET_REF_PREFIX = "secretKeyRef:";

export type ValueType = "plain" | "secretRef";

export interface ValueEntry {
  key: string;
  type: ValueType;
  // For secretRef entries this is the reference path (e.g.
  // "provider-credentials/key"), never secret material itself.
  value: string;
}

export function parseValueEntry(key: string, raw: string): ValueEntry {
  if (raw.startsWith(SECRET_REF_PREFIX)) {
    return { key, type: "secretRef", value: raw.slice(SECRET_REF_PREFIX.length) };
  }
  if (raw.startsWith(PLAIN_PREFIX)) {
    return { key, type: "plain", value: raw.slice(PLAIN_PREFIX.length) };
  }
  return { key, type: "plain", value: raw };
}

export function encodeValueEntry(entry: ValueEntry): string {
  return entry.type === "secretRef" ? `${SECRET_REF_PREFIX}${entry.value}` : `${PLAIN_PREFIX}${entry.value}`;
}

// Reference entries render as immutable chips: the editor never exposes an
// input that could accept secret material, and references are never resolved
// client-side.
export function isSecretRef(raw: string): boolean {
  return raw.startsWith(SECRET_REF_PREFIX);
}
