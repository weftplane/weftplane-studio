import type { Curation, PolicyState } from "../api/types.js";

// Renders the server-reported policy state; pending pieces stay usable in a
// draft but remain flagged, and publish-time policy is decided elsewhere.
export function PolicyBadge({ state }: { state: PolicyState }) {
  if (state === "pending") {
    return (
      <span className="tag tag-warn" title="policy pending: usable in drafts, flagged for publish-time policy">
        policy pending
      </span>
    );
  }
  return (
    <span className="tag tag-ok" title="policy state clear">
      clear
    </span>
  );
}

export function CurationBadge({ curation }: { curation?: Curation }) {
  if (!curation) return null;
  return <span className="tag">{curation}</span>;
}

export function CosignBadge({ status }: { status?: string }) {
  if (!status) return null;
  return (
    <span className={`tag ${status === "verified" ? "tag-ok" : "tag-warn"}`} title="cosign verification status">
      sig: {status}
    </span>
  );
}
