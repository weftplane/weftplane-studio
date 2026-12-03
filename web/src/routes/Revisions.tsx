import { useEffect, useMemo, useState } from "react";
import { Problem } from "../api/client.js";
import { listRevisions } from "../api/studio.js";
import type { RevisionBody } from "../api/types.js";
import { DigestChip } from "../components/DigestChip.js";
import { ProblemBanner } from "../components/ProblemBanner.js";
import { canonicalJson, diffRevisions, type DiffRow } from "../lib/diff.js";
import { useDraft } from "../state/draft.jsx";
import { useWorkspace } from "../state/workspace.jsx";

export function RevisionsPage() {
  const { draft, problem: draftProblem, loading } = useDraft();
  const { selected } = useWorkspace();
  const [bodies, setBodies] = useState<RevisionBody[]>([]);
  const [problem, setProblem] = useState<Problem | null>(null);

  useEffect(() => {
    if (!draft) return;
    let alive = true;
    listRevisions(selected, draft.id)
      .then((doc) => {
        if (alive) {
          // The history list carries full revision bodies, newest last per
          // server ordering; sort descending for display.
          setBodies([...doc.items].sort((a, b) => b.revision - a.revision));
          setProblem(null);
        }
      })
      .catch((err: unknown) => {
        if (alive) setProblem(err instanceof Problem ? err : new Problem(0, "revisions", String(err)));
      });
    return () => {
      alive = false;
    };
  }, [draft, selected]);

  if (loading) return <p className="muted">Loading draft…</p>;
  if (draftProblem) return <ProblemBanner problem={draftProblem} />;
  if (!draft) return <p className="muted">No draft selected.</p>;

  const latest = bodies[0] ?? null;
  const previous = bodies[1] ?? null;

  return (
    <div className="page">
      <h1>Revisions</h1>
      <p className="muted">
        Every save forks a new immutable revision addressed by its content hash. Revisions are never
        edited in place; edits land as a new revision.
      </p>
      {problem ? <ProblemBanner problem={problem} /> : null}
      <section className="panel">
        <h2>History</h2>
        {bodies.length === 0 ? (
          <p className="muted">No revisions yet.</p>
        ) : (
          <ul className="revision-list">
            {bodies.map((b) => (
              <li key={b.revision} className="revision-row">
                <span>revision {b.revision}</span> <DigestChip digest={b.revisionHash} />
                {b.created_at ? <span className="muted">{new Date(b.created_at).toLocaleString()}</span> : null}
              </li>
            ))}
          </ul>
        )}
      </section>
      {latest && previous ? (
        <DiffTable rows={diffRevisions(previous, latest)} before={previous} after={latest} />
      ) : (
        <section className="panel">
          <h2>Diff</h2>
          <p className="muted">Two revisions are needed for a diff.</p>
        </section>
      )}
    </div>
  );
}

export function DiffTable({ rows, before, after }: { rows: DiffRow[]; before: RevisionBody; after: RevisionBody }) {
  return (
    <section className="panel">
      <h2>
        Diff: revision {before.revision} → revision {after.revision}
      </h2>
      <p className="muted">
        Canonical JSON diff — object keys are sorted before comparison, so key order never counts as
        a change.
      </p>
      {rows.length === 0 ? (
        <p>Identical content.</p>
      ) : (
        <table className="data-table diff-table">
          <thead>
            <tr>
              <th scope="col">Path</th>
              <th scope="col">Change</th>
              <th scope="col">Before</th>
              <th scope="col">After</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((row) => (
              <tr key={row.path} className={`diff-${row.kind}`}>
                <td>
                  <code>{row.path}</code>
                </td>
                <td>{row.kind}</td>
                <td>
                  <code>{row.before ?? "—"}</code>
                </td>
                <td>
                  <code>{row.after ?? "—"}</code>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  );
}

export function revisionBodyJson(rev: RevisionBody): string {
  return canonicalJson(rev);
}

export function useRevisionPairs(a: RevisionBody | null, b: RevisionBody | null): DiffRow[] {
  return useMemo(() => (a && b ? diffRevisions(a, b) : []), [a, b]);
}
