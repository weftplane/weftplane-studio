import { useEffect, useState } from "react";
import { Problem } from "../api/client.js";
import { listCatalog } from "../api/studio.js";
import type { ArtifactKind, CatalogEntry } from "../api/types.js";
import { DigestChip } from "../components/DigestChip.js";
import { CosignBadge, CurationBadge, PolicyBadge } from "../components/PolicyBadge.js";
import { ProblemBanner } from "../components/ProblemBanner.js";
import { useDraft } from "../state/draft.jsx";
import { useWorkspace } from "../state/workspace.jsx";

const KINDS: ArtifactKind[] = ["tool", "mcp", "skill", "prompt", "subAgent"];

export function CatalogPage() {
  const { selected } = useWorkspace();
  const [entries, setEntries] = useState<CatalogEntry[]>([]);
  const [problem, setProblem] = useState<Problem | null>(null);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    let alive = true;
    setLoading(true);
    listCatalog(selected)
      .then((doc) => {
        if (!alive) return;
        setEntries(doc.items);
        setProblem(null);
      })
      .catch((err: unknown) => {
        if (alive) setProblem(err instanceof Problem ? err : new Problem(0, "catalog", String(err)));
      })
      .finally(() => {
        if (alive) setLoading(false);
      });
    return () => {
      alive = false;
    };
  }, [selected]);

  return (
    <div className="page">
      <h1>Catalog</h1>
      <p className="muted">
        One pane per artifact kind. What is listed here is decided server-side (visibility and
        policy state arrive resolved); adding a piece pins its digest into the draft.
      </p>
      {problem ? <ProblemBanner problem={problem} /> : null}
      {loading ? <p className="muted">Loading…</p> : null}
      <div className="pane-grid">
        {KINDS.map((kind) => (
          <CatalogPane key={kind} kind={kind} entries={entries.filter((e) => e.kind === kind)} />
        ))}
      </div>
    </div>
  );
}

function CatalogPane({ kind, entries }: { kind: ArtifactKind; entries: CatalogEntry[] }) {
  const { addFromCatalog, hasPiece } = useDraft();
  return (
    <section aria-labelledby={`pane-${kind}`} className="panel pane">
      <h2 id={`pane-${kind}`}>{kind}</h2>
      {entries.length === 0 ? <p className="muted">Nothing visible.</p> : null}
      <ul className="pane-list">
        {entries.map((e) => {
          const added = hasPiece(e.kind, e.name);
          return (
            <li key={e.id} className="pane-row">
              <div>
                <strong>{e.name}</strong>
                {e.description ? <div className="muted">{e.description}</div> : null}
                {e.latest ? (
                  <div className="pane-meta">
                    <DigestChip digest={e.latest.digest} /> <PolicyBadge state={e.latest.policy_state} />
                  </div>
                ) : null}
                <div className="pane-meta">
                  <CurationBadge curation={e.curation} /> <CosignBadge status={e.cosign_status} />
                </div>
              </div>
              <button
                type="button"
                disabled={added || !e.latest}
                onClick={() => addFromCatalog(e)}
                title={added ? "already in the draft" : "pin this piece into the draft"}
              >
                {added ? "In draft" : "Add to draft"}
              </button>
            </li>
          );
        })}
      </ul>
    </section>
  );
}
