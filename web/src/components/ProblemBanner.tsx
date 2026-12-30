import type { Problem } from "../api/client.js";

interface DetailRow {
  pointer?: string;
  code?: string;
  message?: string;
  ruleId?: string;
  ruleIds?: string[];
}

function detailRows(details: unknown): DetailRow[] | null {
  if (!Array.isArray(details)) return null;
  const rows: DetailRow[] = [];
  for (const item of details) {
    if (item && typeof item === "object") rows.push(item as DetailRow);
  }
  return rows.length > 0 ? rows : null;
}

export function ProblemBanner({ problem }: { problem: Problem }) {
  const details = detailRows(problem.details);
  const ruleIds = Array.isArray((problem as Problem & { ruleIds?: unknown }).ruleIds)
    ? ((problem as Problem & { ruleIds?: string[] }).ruleIds ?? [])
    : [];
  return (
    <div role="alert" className="banner banner-problem">
      <span aria-hidden="true" className="banner-icon">
        ⛔
      </span>
      <div>
        <strong>{problem.title}</strong>
        <div className="banner-meta">
          {problem.detail ? <div>{problem.detail}</div> : null}
          {ruleIds.length > 0 ? <div>ruleIds: {ruleIds.join(", ")}</div> : null}
          {problem.piece?.name ? (
            <div>
              piece: <code>{problem.piece.name}</code>
              {problem.piece.digest ? (
                <>
                  {" "}
                  · <code>{problem.piece.digest}</code>
                </>
              ) : null}
              {problem.piece.reason ? <span className="muted"> — {problem.piece.reason}</span> : null}
            </div>
          ) : null}
          {details ? (
            <ul className="problem-details">
              {details.map((d, i) => (
                <li key={i}>
                  {d.code ? <code>{d.code}</code> : null}
                  {d.pointer ? (
                    <>
                      {" "}
                      <code>{d.pointer}</code>
                    </>
                  ) : null}
                  {d.message ? <> — {d.message}</> : null}
                </li>
              ))}
            </ul>
          ) : null}
          {problem.requestId ? (
            <div>
              requestId: <code>{problem.requestId}</code>
            </div>
          ) : null}
          <div>
            <code>{problem.type}</code> ({problem.status})
          </div>
        </div>
      </div>
    </div>
  );
}
