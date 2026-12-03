import { useMemo, useState } from "react";
import type { Draft, ReferralPiece, RevisionBody } from "../api/types.js";
import { DigestChip } from "../components/DigestChip.js";
import { PolicyBadge, CurationBadge } from "../components/PolicyBadge.js";
import { ProblemBanner } from "../components/ProblemBanner.js";
import { PublishDialog } from "../components/PublishDialog.js";
import { pinError } from "../lib/pins.js";
import { parseValueEntry, type ValueType } from "../lib/values.js";
import { useDraft } from "../state/draft.jsx";

const LIST_SECTIONS: Array<{ key: "tools" | "skills" | "prompts" | "subAgents"; title: string }> = [
  { key: "tools", title: "Tools" },
  { key: "skills", title: "Skills" },
  { key: "prompts", title: "Prompts" },
  { key: "subAgents", title: "Sub-agents" },
];

export function ComposePage() {
  const draftState = useDraft();
  const { draft, body, loading, problem } = draftState;
  const [publishing, setPublishing] = useState(false);

  if (loading) return <p className="muted">Loading draft…</p>;
  if (problem) {
    return (
      <div className="page">
        <h1>Compose</h1>
        <ProblemBanner problem={problem} />
      </div>
    );
  }
  if (!draft || !body) {
    return (
      <div className="page">
        <h1>Compose</h1>
        <p className="muted">
          No draft yet. Add a piece from the catalog to start one — composition pins digests, it
          never authors dependency content.
        </p>
      </div>
    );
  }

  return (
    <div className="page">
      <div className="page-head">
        <h1>Compose</h1>
        <div className="page-actions">
          <button type="button" onClick={() => void draftState.save()} disabled={draftState.saving}>
            {draftState.saving ? "Saving…" : "Save revision"}
          </button>
          <button type="button" onClick={() => setPublishing(true)} disabled={!draft.revision_hash}>
            Publish…
          </button>
        </div>
      </div>
      <DefinitionCanvas draft={draft} body={body} />
      {publishing ? (
        <PublishDialog
          draft={draft}
          onClose={() => setPublishing(false)}
          onPublished={() => void draftState.reload()}
        />
      ) : null}
    </div>
  );
}

// The canvas renders the assembled referral graph. Pending pieces are
// visually flagged everywhere they appear; pin validity is a display mirror
// of the server's save-time validation, never the enforcement itself.
export function DefinitionCanvas({ draft, body }: { draft: Draft; body: RevisionBody }) {
  const { setName } = useDraft();
  return (
    <div className="canvas">
      <section className="panel">
        <h2>Draft</h2>
        <label htmlFor="draft-name">Name</label>
        <input id="draft-name" value={draft.name} onChange={(e) => setName(e.target.value)} />
        <p className="muted canvas-meta">
          status <code>{draft.status}</code> · revision {draft.revision}
          {draft.revision_hash ? (
            <>
              {" "}
              · <DigestChip digest={draft.revision_hash} />
            </>
          ) : null}
          {draft.published_digest ? (
            <>
              {" "}
              · published <DigestChip digest={draft.published_digest} />
            </>
          ) : null}
        </p>
      </section>

      <section className="panel">
        <h2>Model profile</h2>
        <p>
          {body.base.modelProfile.ref.name} <DigestChip digest={body.base.modelProfile.ref.digest} />
        </p>
      </section>

      <section className="panel">
        <h2>Instructions</h2>
        <InstructionsEditor body={body} />
      </section>

      {LIST_SECTIONS.map(({ key, title }) => (
        <section key={key} className="panel">
          <h2>{title}</h2>
          <ReferralList kind={key} refs={body.base[key]} pieces={body.pieces} />
        </section>
      ))}

      <section className="panel">
        <h2>Values</h2>
        <ValuesEditor body={body} />
      </section>
    </div>
  );
}

function InstructionsEditor({ body }: { body: RevisionBody }) {
  const { setInstructions } = useDraft();
  return (
    <>
      <label htmlFor="draft-instructions" className="visually-hidden">
        Instructions
      </label>
      <textarea
        id="draft-instructions"
        rows={6}
        value={body.base.instructions.inline}
        onChange={(e) => setInstructions(e.target.value)}
      />
      <p className="muted">Hashed into the revision at save time.</p>
    </>
  );
}

function ReferralList({
  kind,
  refs,
  pieces,
}: {
  kind: "tools" | "skills" | "prompts" | "subAgents";
  refs: ReferralPiece[];
  pieces: ReferralPiece[];
}) {
  const { removePiece, catalogEntry } = useDraft();
  if (refs.length === 0) return <p className="muted">None pinned.</p>;
  return (
    <ul className="referral-list">
      {refs.map((r) => {
        const piece = pieces.find((p) => p.name === r.name);
        const pin = pinError(r.kind, r.digest);
        const curation = catalogEntry(r.kind, r.name)?.curation;
        return (
          <li key={`${r.kind}-${r.name}`} className={`referral-row ${piece?.policy_state === "pending" ? "piece-pending" : ""}`}>
            <div>
              <strong>{r.name}</strong> <span className="muted">({r.kind})</span> <DigestChip digest={r.digest} />
              {r.source_referral ? (
                <div className="muted">
                  provenance: <code>{r.source_referral}</code>
                </div>
              ) : null}
              {piece ? (
                <div className="pane-meta">
                  {piece.policy_state ? <PolicyBadge state={piece.policy_state} /> : null}
                  <CurationBadge curation={curation} />
                </div>
              ) : null}
              {pin ? <div className="pin-invalid">{pin}</div> : null}
            </div>
            <button type="button" onClick={() => removePiece(r.kind, r.name)}>
              Remove
            </button>
          </li>
        );
      })}
    </ul>
  );
}

function ValuesEditor({ body }: { body: RevisionBody }) {
  const { setValue, addValue, removeValue } = useDraft();
  const [newKey, setNewKey] = useState("");
  const [newType, setNewType] = useState<ValueType>("plain");
  const [newRef, setNewRef] = useState("");
  const entries = useMemo(
    () => Object.entries(body.values).map(([key, raw]) => parseValueEntry(key, raw)),
    [body.values],
  );

  return (
    <div>
      <table className="data-table values-table">
        <thead>
          <tr>
            <th scope="col">Key</th>
            <th scope="col">Type</th>
            <th scope="col">Value</th>
            <th scope="col">
              <span className="visually-hidden">Actions</span>
            </th>
          </tr>
        </thead>
        <tbody>
          {entries.map((entry) => (
            <tr key={entry.key}>
              <td>
                <code>{entry.key}</code>
              </td>
              <td>{entry.type === "secretRef" ? "secretKeyRef" : "plain"}</td>
              <td>
                {entry.type === "secretRef" ? (
                  // Reference entries are immutable chips: no input may carry
                  // secret material, and references are never resolved here.
                  <code className="secret-chip" title="reference only — never resolved by studio, never sent to the sandbox">
                    secretKeyRef:{entry.value}
                  </code>
                ) : (
                  <label className="visually-hidden" htmlFor={`val-${entry.key}`}>
                    Value for {entry.key}
                  </label>
                )}
                {entry.type === "plain" ? (
                  <input
                    id={`val-${entry.key}`}
                    value={entry.value}
                    onChange={(e) => setValue(entry.key, e.target.value)}
                  />
                ) : null}
              </td>
              <td>
                <button type="button" onClick={() => removeValue(entry.key)} aria-label={`Remove ${entry.key}`}>
                  ✕
                </button>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      <div className="values-add">
        <label htmlFor="new-value-key">New entry key</label>
        <input id="new-value-key" value={newKey} onChange={(e) => setNewKey(e.target.value)} />
        <label htmlFor="new-value-type">Entry type</label>
        <select id="new-value-type" value={newType} onChange={(e) => setNewType(e.target.value as ValueType)}>
          <option value="plain">plain value</option>
          <option value="secretRef">secretKeyRef reference</option>
        </select>
        {newType === "secretRef" ? (
          <>
            <label htmlFor="new-value-ref">Reference path</label>
            <input
              id="new-value-ref"
              value={newRef}
              placeholder="credentials-provider/key"
              onChange={(e) => setNewRef(e.target.value)}
            />
          </>
        ) : null}
        <button
          type="button"
          disabled={!newKey.trim() || (newType === "secretRef" ? !newRef.trim() : false)}
          onClick={() => {
            if (newType === "secretRef") addValue(newKey.trim(), "secretRef", newRef.trim());
            else addValue(newKey.trim(), "plain", "");
            setNewKey("");
            setNewRef("");
          }}
        >
          Add
        </button>
        <p className="muted">Reference entries are carried as references only and are never resolved.</p>
      </div>
    </div>
  );
}
