import { describe, expect, it } from "vitest";
import { canonicalJson, diffRevisions } from "../lib/diff.js";
import type { Digest, RevisionBody } from "../api/types.js";
import { revision6, revision7 } from "../mocks/fixtures.js";

const EXTRA_SKILL_DIGEST: Digest = `sha256:${"a".repeat(64)}`;

function rev(overrides: Partial<RevisionBody>): RevisionBody {
  return { ...revision7, ...overrides };
}

describe("canonicalJson", () => {
  it("is stable under key reordering", () => {
    expect(canonicalJson({ a: 1, b: { c: 2, d: 3 } })).toBe(canonicalJson({ b: { d: 3, c: 2 }, a: 1 }));
  });

  it("distinguishes array order", () => {
    expect(canonicalJson([1, 2])).not.toBe(canonicalJson([2, 1]));
  });
});

describe("diffRevisions", () => {
  it("returns no rows for identical content", () => {
    expect(diffRevisions(revision7, structuredClone(revision7))).toEqual([]);
  });

  it("shows an edited instruction as one changed row", () => {
    const edited = rev({
      base: { ...revision7.base, instructions: { inline: "New wording." } },
    });
    const rows = diffRevisions(revision7, edited);
    const instructionRows = rows.filter((r) => r.path === "base.instructions.inline");
    expect(instructionRows).toHaveLength(1);
    expect(instructionRows[0].kind).toBe("changed");
    expect(instructionRows[0].after).toBe(JSON.stringify("New wording."));
  });

  it("reports revision and revisionHash changes", () => {
    const rows = diffRevisions(revision6, revision7);
    const paths = rows.map((r) => r.path);
    expect(paths).toContain("revision");
    expect(paths).toContain("revisionHash");
    const revisionRow = rows.find((r) => r.path === "revision")!;
    expect(revisionRow.before).toBe("6");
    expect(revisionRow.after).toBe("7");
  });

  it("reports added and removed values", () => {
    const withExtra = rev({ values: { ...revision7.values, timeout: "plain:30s" } });
    const added = diffRevisions(revision7, withExtra);
    expect(added).toContainEqual({ path: "values.timeout", kind: "added", after: '"plain:30s"' });

    const withoutLogLevel = rev({ values: { apiKey: revision7.values["apiKey"] } });
    const removed = diffRevisions(revision7, withoutLogLevel);
    expect(removed).toContainEqual({ path: "values.logLevel", kind: "removed", before: '"plain:info"' });
  });

  it("addresses array elements by index", () => {
    const extraSkill = rev({
      base: {
        ...revision7.base,
        skills: [...revision7.base.skills, { kind: "skill", name: "postmortem", digest: EXTRA_SKILL_DIGEST }],
      },
      pieces: [
        ...revision7.pieces,
        {
          kind: "skill",
          name: "postmortem",
          digest: EXTRA_SKILL_DIGEST,
          resolved_at: "2026-11-17T10:12:00Z",
          policy_state: "clear",
        },
      ],
    });
    const rows = diffRevisions(revision7, extraSkill);
    expect(rows.map((r) => r.path)).toContain("base.skills[1].name");
    expect(rows.map((r) => r.path)).toContain("pieces[3].policy_state");
    const nameRow = rows.find((r) => r.path === "base.skills[1].name");
    expect(nameRow?.kind).toBe("added");
  });

  it("sorts rows by path", () => {
    const rows = diffRevisions(revision6, revision7);
    const sorted = [...rows].sort((a, b) => (a.path < b.path ? -1 : a.path > b.path ? 1 : 0));
    expect(rows).toEqual(sorted);
  });
});
