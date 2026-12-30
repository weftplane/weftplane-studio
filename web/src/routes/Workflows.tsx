import { useCallback, useEffect, useState } from "react";
import { Problem } from "../api/client.js";
import { createWorkflowText, listWorkflows, validateWorkflowText } from "../api/studio.js";
import type { WorkflowDraft } from "../api/types.js";
import { DigestChip } from "../components/DigestChip.js";
import { ProblemBanner } from "../components/ProblemBanner.js";
import { useWorkspace } from "../state/workspace.jsx";

const SAMPLE = `name: incident-triage
spec:
  maxDuration: 10m
  failurePolicy: failFast
  triggers:
    - type: manual
  steps:
    - name: triage
      type: agent
      agentRef:
        kind: agent
        name: triage-agent
        digest: sha256:0000000000000000000000000000000000000000000000000000000000000000
      timeout: 5m
`;

function contentTypeOf(text: string): string {
  return text.trimStart().startsWith("{") ? "application/json" : "application/yaml";
}

export function WorkflowsPage() {
  const { selected } = useWorkspace();
  const [items, setItems] = useState<WorkflowDraft[]>([]);
  const [text, setText] = useState(SAMPLE);
  const [problem, setProblem] = useState<Problem | null>(null);
  const [status, setStatus] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const reload = useCallback(() => {
    let alive = true;
    listWorkflows(selected)
      .then((doc) => {
        if (alive) setItems(doc.items);
      })
      .catch((err: unknown) => {
        if (alive) setProblem(err instanceof Problem ? err : new Problem(0, "workflows", String(err)));
      });
    return () => {
      alive = false;
    };
  }, [selected]);

  useEffect(() => reload(), [reload]);

  async function onValidate() {
    setBusy(true);
    setStatus(null);
    setProblem(null);
    try {
      await validateWorkflowText(selected, text, contentTypeOf(text));
      setStatus("Workflow is valid (§6.2 validation suite passed). Nothing was stored.");
    } catch (err: unknown) {
      setProblem(err instanceof Problem ? err : new Problem(0, "workflows", String(err)));
    } finally {
      setBusy(false);
    }
  }

  async function onSave() {
    setBusy(true);
    setStatus(null);
    setProblem(null);
    try {
      const saved = await createWorkflowText(selected, text, contentTypeOf(text));
      setStatus(`Saved ${saved.name} as revision ${saved.revision}.`);
      reload();
    } catch (err: unknown) {
      setProblem(err instanceof Problem ? err : new Problem(0, "workflows", String(err)));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="page">
      <h1>Workflows</h1>
      <p className="muted">
        Alpha authoring only: edit YAML or JSON, validate server-side, and save immutable revisions.
        There is no run button — execution requires the operator workflow controller.
      </p>
      {problem ? <ProblemBanner problem={problem} /> : null}
      {status ? (
        <p role="status" className="banner banner-ok">
          {status}
        </p>
      ) : null}
      <section className="panel">
        <h2>Editor</h2>
        <label htmlFor="workflow-editor">Workflow draft (YAML or JSON)</label>
        <textarea
          id="workflow-editor"
          className="code-editor"
          spellCheck={false}
          rows={18}
          value={text}
          onChange={(e) => setText(e.target.value)}
        />
        <div className="toolbar">
          <button type="button" onClick={() => void onValidate()} disabled={busy || text.trim() === ""}>
            Validate
          </button>
          <button type="button" onClick={() => void onSave()} disabled={busy || text.trim() === ""}>
            Save draft
          </button>
        </div>
      </section>
      <section className="panel">
        <h2>Saved drafts</h2>
        {items.length === 0 ? (
          <p className="muted">No workflow drafts yet.</p>
        ) : (
          <table className="data-table">
            <thead>
              <tr>
                <th scope="col">Name</th>
                <th scope="col">Revision</th>
                <th scope="col">Content hash</th>
                <th scope="col">Updated</th>
              </tr>
            </thead>
            <tbody>
              {items.map((w) => (
                <tr key={w.id}>
                  <td>{w.name}</td>
                  <td>{w.revision}</td>
                  <td>
                    <DigestChip digest={w.revisionHash} />
                  </td>
                  <td>{new Date(w.updated_at).toLocaleString()}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </section>
    </div>
  );
}
