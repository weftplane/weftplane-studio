import { useCallback, useEffect, useState } from "react";
import { Problem } from "../api/client.js";
import { cancelRun, getRun, getTranscript, listRunResults, listRuns, submitRun } from "../api/studio.js";
import type { Run, RunResult, Transcript } from "../api/types.js";
import { DigestChip } from "../components/DigestChip.js";
import { ProblemBanner } from "../components/ProblemBanner.js";
import { useWorkspace } from "../state/workspace.jsx";

const ACTIVE = new Set(["queued", "provisioning", "running", "finalizing"]);

const SAMPLE_MANIFEST = {
  manifestId: "00000000-0000-7000-8000-000000000000",
  candidate: { draftRevision: "sha256:0000000000000000000000000000000000000000000000000000000000000000" },
  evalSet: { id: "00000000-0000-7000-8000-000000000000", version: 1 },
  graders: ["exact-match"],
  ackSensitiveCases: false,
};

export function RunsPage() {
  const { selected } = useWorkspace();
  const [runs, setRuns] = useState<Run[]>([]);
  const [active, setActive] = useState<string | null>(null);
  const [detail, setDetail] = useState<Run | null>(null);
  const [results, setResults] = useState<RunResult[]>([]);
  const [transcript, setTranscript] = useState<Transcript | null>(null);
  const [manifestText, setManifestText] = useState(JSON.stringify(SAMPLE_MANIFEST, null, 2));
  const [problem, setProblem] = useState<Problem | null>(null);
  const [status, setStatus] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const reload = useCallback(() => {
    let alive = true;
    listRuns(selected)
      .then((doc) => {
        if (alive) setRuns(doc.items);
      })
      .catch((err: unknown) => {
        if (alive) setProblem(err instanceof Problem ? err : new Problem(0, "runs", String(err)));
      });
    return () => {
      alive = false;
    };
  }, [selected]);

  useEffect(() => reload(), [reload]);

  const loadRun = useCallback(
    (runId: string) => {
      let alive = true;
      Promise.all([getRun(selected, runId), listRunResults(selected, runId)])
        .then(([run, res]) => {
          if (!alive) return;
          setDetail(run);
          setResults(res.items);
        })
        .catch((err: unknown) => {
          if (alive) setProblem(err instanceof Problem ? err : new Problem(0, "runs", String(err)));
        });
      return () => {
        alive = false;
      };
    },
    [selected],
  );

  useEffect(() => {
    if (!active) {
      setDetail(null);
      setResults([]);
      setTranscript(null);
      return;
    }
    return loadRun(active);
  }, [active, loadRun]);

  async function onSubmit() {
    setBusy(true);
    setStatus(null);
    setProblem(null);
    try {
      const manifest = JSON.parse(manifestText) as unknown;
      const accepted = await submitRun(selected, manifest);
      setStatus(`Run ${accepted.runId} ${accepted.status}.`);
      setActive(accepted.runId);
      reload();
    } catch (err: unknown) {
      setProblem(err instanceof Problem ? err : new Problem(0, "runs", String(err)));
    } finally {
      setBusy(false);
    }
  }

  async function onCancel(runId: string) {
    setBusy(true);
    setStatus(null);
    setProblem(null);
    try {
      await cancelRun(selected, runId);
      setStatus("Cancellation requested.");
      reload();
      if (active === runId) loadRun(runId);
    } catch (err: unknown) {
      setProblem(err instanceof Problem ? err : new Problem(0, "runs", String(err)));
    } finally {
      setBusy(false);
    }
  }

  async function onTranscript(runId: string, caseId: string) {
    setProblem(null);
    try {
      setTranscript(await getTranscript(selected, runId, caseId));
    } catch (err: unknown) {
      setProblem(err instanceof Problem ? err : new Problem(0, "runs", String(err)));
    }
  }

  return (
    <div className="page">
      <h1>Runs</h1>
      <p className="muted">
        Each run cites a frozen eval-set version and a pinned candidate. Results are append-only;
        transcripts are served redacted and only when stored.
      </p>
      {problem ? <ProblemBanner problem={problem} /> : null}
      {status ? (
        <p role="status" className="banner banner-ok">
          {status}
        </p>
      ) : null}
      <section className="panel">
        <h2>Runs</h2>
        {runs.length === 0 ? (
          <p className="muted">No runs in this workspace.</p>
        ) : (
          <table className="data-table">
            <thead>
              <tr>
                <th scope="col">Run</th>
                <th scope="col">Status</th>
                <th scope="col">Candidate</th>
                <th scope="col">Created</th>
                <th scope="col">Actions</th>
              </tr>
            </thead>
            <tbody>
              {runs.map((r) => (
                <tr key={r.id} className={active === r.id ? "selected" : undefined}>
                  <td>
                    <code>{r.id}</code>
                  </td>
                  <td>
                    {r.status}
                    {r.incomplete ? " (incomplete)" : ""}
                  </td>
                  <td>
                    <DigestChip digest={r.candidate_ref as `sha256:${string}`} />
                  </td>
                  <td>{new Date(r.created_at).toLocaleString()}</td>
                  <td>
                    <button type="button" onClick={() => setActive(r.id)}>
                      Inspect
                    </button>{" "}
                    {ACTIVE.has(r.status) ? (
                      <button type="button" onClick={() => void onCancel(r.id)} disabled={busy}>
                        Cancel
                      </button>
                    ) : null}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </section>
      <section className="panel">
        <h2>Submit run manifest</h2>
        <label htmlFor="manifest-editor">JSON manifest</label>
        <textarea
          id="manifest-editor"
          className="code-editor"
          spellCheck={false}
          rows={12}
          value={manifestText}
          onChange={(e) => setManifestText(e.target.value)}
        />
        <div className="toolbar">
          <button type="button" onClick={() => void onSubmit()} disabled={busy}>
            Submit run
          </button>
        </div>
      </section>
      {detail ? (
        <section className="panel">
          <h2>Run {detail.id}</h2>
          <p className="muted">
            status {detail.status} · failure modifier {detail.failure_modifier} · started{" "}
            {detail.started_at ? new Date(detail.started_at).toLocaleString() : "—"} · ended{" "}
            {detail.ended_at ? new Date(detail.ended_at).toLocaleString() : "—"}
          </p>
          {detail.score ? (
            <p>
              Pass rate: {(detail.score.passRate * 100).toFixed(1)}% ({Object.keys(detail.score.perGrader).length}{" "}
              graders)
            </p>
          ) : null}
          {detail.sandbox_conditions.length > 0 ? (
            <ul>
              {detail.sandbox_conditions.map((c, i) => (
                <li key={i}>
                  {c.type}: {c.status}
                  {c.reason ? ` — ${c.reason}` : ""}
                </li>
              ))}
            </ul>
          ) : null}
          <h3>Results</h3>
          {results.length === 0 ? (
            <p className="muted">No results recorded yet.</p>
          ) : (
            <table className="data-table">
              <thead>
                <tr>
                  <th scope="col">Case</th>
                  <th scope="col">Grader</th>
                  <th scope="col">Score</th>
                  <th scope="col">Passed</th>
                  <th scope="col">Reason</th>
                  <th scope="col">Transcript</th>
                </tr>
              </thead>
              <tbody>
                {results.map((r, i) => (
                  <tr key={`${r.caseId}-${r.graderId}-${r.attempt ?? 0}-${i}`}>
                    <td>{r.caseId}</td>
                    <td>{r.graderId}</td>
                    <td>{r.score}</td>
                    <td>{r.passed ? "yes" : "no"}</td>
                    <td>{r.reason}</td>
                    <td>
                      <button type="button" onClick={() => void onTranscript(detail.id, r.caseId)}>
                        View
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
          {transcript ? (
            <div className="transcript">
              <h3>
                Transcript for {transcript.caseId} (redaction ruleset {transcript.redactionRuleset})
              </h3>
              {transcript.entries.map((e) => (
                <div key={e.seq} className="transcript-entry">
                  <strong>{e.role}</strong>
                  {e.truncated ? " (truncated)" : ""}
                  <pre>{e.bodyRedacted}</pre>
                </div>
              ))}
            </div>
          ) : null}
        </section>
      ) : null}
    </div>
  );
}
