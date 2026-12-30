import { useCallback, useEffect, useState } from "react";
import { Problem } from "../api/client.js";
import { createEvalSet, getEvalSetVersion, listEvalSets, publishEvalSetVersion } from "../api/studio.js";
import type { EvalSet, EvalSetInput, EvalSetVersion } from "../api/types.js";
import { ProblemBanner } from "../components/ProblemBanner.js";
import { useWorkspace } from "../state/workspace.jsx";

const SAMPLE_SET: EvalSetInput = {
  name: "incident-triage-smoke",
  graders: [{ id: "exact-match" }],
  cases: [
    {
      caseId: "case-1",
      dataClass: "internal",
      inputs: [{ role: "user", content: "Summarize the incident." }],
      expected: { referenceAnswer: "A concise summary." },
    },
  ],
};

function parseInput(text: string): EvalSetInput {
  const value = JSON.parse(text) as unknown;
  if (!value || typeof value !== "object" || Array.isArray(value)) {
    throw new Error("eval-set body must be a JSON object");
  }
  return value as EvalSetInput;
}

export function EvalSetsPage() {
  const { selected } = useWorkspace();
  const [sets, setSets] = useState<EvalSet[]>([]);
  const [active, setActive] = useState<string | null>(null);
  const [version, setVersion] = useState<EvalSetVersion | null>(null);
  const [text, setText] = useState(JSON.stringify(SAMPLE_SET, null, 2));
  const [problem, setProblem] = useState<Problem | null>(null);
  const [status, setStatus] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const reload = useCallback(() => {
    let alive = true;
    listEvalSets(selected)
      .then((doc) => {
        if (!alive) return;
        setSets(doc.items);
      })
      .catch((err: unknown) => {
        if (alive) setProblem(err instanceof Problem ? err : new Problem(0, "eval-sets", String(err)));
      });
    return () => {
      alive = false;
    };
  }, [selected]);

  useEffect(() => reload(), [reload]);

  useEffect(() => {
    if (active === null) {
      setVersion(null);
      return;
    }
    const set = sets.find((s) => s.id === active);
    if (!set) return;
    let alive = true;
    getEvalSetVersion(selected, set.id, set.latest_version)
      .then((v) => {
        if (alive) setVersion(v);
      })
      .catch((err: unknown) => {
        if (alive) setProblem(err instanceof Problem ? err : new Problem(0, "eval-sets", String(err)));
      });
    return () => {
      alive = false;
    };
  }, [active, selected, sets]);

  async function runAction(action: () => Promise<unknown>, done: string) {
    setBusy(true);
    setStatus(null);
    setProblem(null);
    try {
      await action();
      setStatus(done);
      reload();
    } catch (err: unknown) {
      setProblem(err instanceof Problem ? err : new Problem(0, "eval-sets", String(err)));
    } finally {
      setBusy(false);
    }
  }

  async function onCreate() {
    let body: EvalSetInput;
    try {
      body = parseInput(text);
    } catch (err: unknown) {
      setProblem(new Problem(0, "invalid-json", "Invalid JSON", String(err)));
      return;
    }
    await runAction(() => createEvalSet(selected, body), "Eval set created as a draft version.");
  }

  async function onPublishVersion() {
    if (!active) return;
    let body: EvalSetInput;
    try {
      body = parseInput(text);
    } catch (err: unknown) {
      setProblem(new Problem(0, "invalid-json", "Invalid JSON", String(err)));
      return;
    }
    await runAction(
      () => publishEvalSetVersion(selected, active, body),
      "Published a new immutable eval-set version.",
    );
  }

  async function loadLatestIntoEditor(set: EvalSet) {
    setActive(set.id);
    try {
      const v = await getEvalSetVersion(selected, set.id, set.latest_version);
      setText(
        JSON.stringify(
          {
            name: set.name,
            graders: v.graders ?? [],
            cases: v.cases,
            ...(v.metadata ? { metadata: v.metadata } : {}),
          },
          null,
          2,
        ),
      );
    } catch {
      // The version remains selected; the editor keeps its current bytes.
    }
  }

  return (
    <div className="page">
      <h1>Eval sets</h1>
      <p className="muted">
        Eval-set versions freeze when published and runs cite set@version. Case text is stored
        redacted under the deployment&apos;s Lens ruleset.
      </p>
      {problem ? <ProblemBanner problem={problem} /> : null}
      {status ? (
        <p role="status" className="banner banner-ok">
          {status}
        </p>
      ) : null}
      <section className="panel">
        <h2>Sets</h2>
        {sets.length === 0 ? (
          <p className="muted">No eval sets in this workspace.</p>
        ) : (
          <table className="data-table">
            <thead>
              <tr>
                <th scope="col">Name</th>
                <th scope="col">Latest version</th>
                <th scope="col">Status</th>
                <th scope="col">Actions</th>
              </tr>
            </thead>
            <tbody>
              {sets.map((s) => (
                <tr key={s.id} className={active === s.id ? "selected" : undefined}>
                  <td>{s.name}</td>
                  <td>{s.latest_version}</td>
                  <td>{s.status}</td>
                  <td>
                    <button type="button" onClick={() => void loadLatestIntoEditor(s)}>
                      Edit / inspect
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </section>
      <section className="panel">
        <h2>Definition JSON</h2>
        <label htmlFor="evalset-editor">Eval-set body (name, graders, cases)</label>
        <textarea
          id="evalset-editor"
          className="code-editor"
          spellCheck={false}
          rows={18}
          value={text}
          onChange={(e) => setText(e.target.value)}
        />
        <div className="toolbar">
          <button type="button" onClick={() => void onCreate()} disabled={busy}>
            Create new set
          </button>
          <button type="button" onClick={() => void onPublishVersion()} disabled={busy || !active}>
            Publish new version of selected set
          </button>
        </div>
        {!active ? <p className="muted">Select a set to publish a new version.</p> : null}
      </section>
      {version ? (
        <section className="panel">
          <h2>
            Selected version {version.version} ({version.status})
          </h2>
          <p className="muted">
            {version.cases.length} case(s) · redaction ruleset{" "}
            {version.metadata?.redactionRuleset ?? "not stamped"} ·{" "}
            {version.published_at ? `published ${new Date(version.published_at).toLocaleString()}` : "draft"}
          </p>
          <table className="data-table">
            <thead>
              <tr>
                <th scope="col">Case</th>
                <th scope="col">Data class</th>
                <th scope="col">Inputs</th>
              </tr>
            </thead>
            <tbody>
              {version.cases.map((c) => (
                <tr key={c.caseId}>
                  <td>{c.caseId}</td>
                  <td>{c.dataClass}</td>
                  <td>{c.inputs.map((i) => `${i.role}: ${i.content}`).join(" | ")}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </section>
      ) : null}
    </div>
  );
}
