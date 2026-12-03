import type { RevisionBody } from "../api/types.js";

export type DiffKind = "added" | "removed" | "changed";

export interface DiffRow {
  path: string;
  kind: DiffKind;
  before?: string;
  after?: string;
}

// Deterministic serialization: object keys sorted, so two revisions whose
// content differs only in key order produce an empty diff.
export function canonicalJson(value: unknown): string {
  return JSON.stringify(sortKeys(value));
}

function sortKeys(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(sortKeys);
  if (value !== null && typeof value === "object") {
    const out: Record<string, unknown> = {};
    for (const k of Object.keys(value as Record<string, unknown>).sort()) {
      out[k] = sortKeys((value as Record<string, unknown>)[k]);
    }
    return out;
  }
  return value;
}

// Flattens to leaf paths (array elements addressed by index). Empty
// containers vanish: an emptied array renders as removed rows for its
// former elements, which is the honest display for a content diff.
export function flatten(value: unknown, prefix = ""): Map<string, string> {
  const out = new Map<string, string>();
  const walk = (v: unknown, path: string) => {
    if (Array.isArray(v)) {
      v.forEach((el, i) => walk(el, `${path}[${i}]`));
      return;
    }
    if (v !== null && typeof v === "object") {
      for (const [k, el] of Object.entries(v)) walk(el, path ? `${path}.${k}` : k);
      return;
    }
    out.set(path, JSON.stringify(v));
  };
  walk(value, prefix);
  return out;
}

export function diffRevisions(before: RevisionBody, after: RevisionBody): DiffRow[] {
  const a = flatten(before);
  const b = flatten(after);
  const rows: DiffRow[] = [];
  for (const [path, v] of a) {
    if (!b.has(path)) rows.push({ path, kind: "removed", before: v });
    else if (b.get(path) !== v) rows.push({ path, kind: "changed", before: v, after: b.get(path) });
  }
  for (const [path, v] of b) {
    if (!a.has(path)) rows.push({ path, kind: "added", after: v });
  }
  return rows.sort((x, y) => (x.path < y.path ? -1 : x.path > y.path ? 1 : 0));
}
