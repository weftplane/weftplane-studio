import { useCallback, useEffect, useRef, useState } from "react";
import { Problem, uuidv7 } from "../api/client.js";
import { getDraft, publishDraft } from "../api/studio.js";
import { DigestChip } from "./DigestChip.js";
import { displayPublishOutcome, displayPublishProblem, type PublishDisplay } from "../lib/publish.js";
import type { Draft } from "../api/types.js";
import { useWorkspace } from "../state/workspace.jsx";

// The dialog relays the publish path's outcome verbatim — "published" (201),
// "pending" (202, resolved by polling the draft), or a problem naming the
// failing piece (409). It never derives an outcome client-side.
export function PublishDialog({ draft, onClose, onPublished }: { draft: Draft; onClose: () => void; onPublished: () => void }) {
  const { selected } = useWorkspace();
  const [display, setDisplay] = useState<PublishDisplay | null>(null);
  const [busy, setBusy] = useState(false);
  // One idempotency key per dialog session: re-checking a pending outcome
  // replays the same publish instead of starting a second one.
  const idempotencyKey = useRef(uuidv7());

  const run = useCallback(async () => {
    if (!draft.revision_hash) return;
    setBusy(true);
    try {
      const res = await publishDraft(selected, draft.id, draft.revision_hash, idempotencyKey.current);
      const next = displayPublishOutcome(res);
      if (next.pending) {
        // A 202 means a referral's policy check is still running: poll the
        // draft for the outcome rather than guessing it here.
        const doc = await getDraft(selected, draft.id);
        if (doc.published_digest) {
          setDisplay({
            outcome: "published",
            pending: false,
            failed: false,
            revision: doc.revision,
            detail: `release digest ${doc.published_digest}`,
          });
          onPublished();
          return;
        }
      }
      setDisplay(next);
      if (next.outcome === "published") onPublished();
    } catch (err) {
      setDisplay(err instanceof Problem ? displayPublishProblem(err) : displayPublishProblem(new Problem(0, "publish", String(err))));
    } finally {
      setBusy(false);
    }
  }, [draft, selected, onPublished]);

  useEffect(() => {
    void run();
    // Initial check only; re-checks are explicit user actions.
  }, []);

  const canPublish = Boolean(draft.revision_hash);

  return (
    <div className="dialog-backdrop">
      <div role="dialog" aria-modal="true" aria-labelledby="publish-title" className="dialog">
        <h2 id="publish-title">Publish “{draft.name}”</h2>
        <p className="muted">
          Revision {draft.revision} <DigestChip digest={draft.revision_hash ?? ""} /> is handed to the
          publish path as-is; the outcome below is relayed verbatim from the policy layer.
        </p>
        {!canPublish ? (
          <p className="muted">This draft has no saved revision yet — save one before publishing.</p>
        ) : null}
        {display ? (
          <div className={`publish-outcome ${display.failed ? "publish-failed" : ""}`}>
            {display.pending ? (
              <p>
                <code>pending</code> — a referral's policy check is still running. Re-check below: the
                replay is idempotent and the draft is polled for the resolved outcome.
              </p>
            ) : null}
            {display.outcome ? (
              <p>
                Outcome: <code>{display.outcome}</code>
                {display.revision !== undefined ? <> (revision {display.revision})</> : null}
              </p>
            ) : null}
            {draft.published_digest ? (
              <p>
                Release digest (from the draft): <DigestChip digest={draft.published_digest} />
              </p>
            ) : null}
            {display.piece ? (
              <p>
                Failing piece: <code>{display.piece}</code>
              </p>
            ) : null}
            {display.detail ? <p className="muted">{display.detail}</p> : null}
          </div>
        ) : (
          <p className="muted" aria-live="polite">
            Checking…
          </p>
        )}
        <div className="dialog-actions">
          {display?.pending ? (
            <button type="button" onClick={() => void run()} disabled={busy || !canPublish}>
              Re-check
            </button>
          ) : null}
          <button type="button" onClick={onClose}>
            Close
          </button>
        </div>
      </div>
    </div>
  );
}
