import { useState } from "react";

// digests never truncate below 12 hex chars; the full
// value is one click away, never elided beyond that.
export function DigestChip({ digest }: { digest: string }) {
  const [open, setOpen] = useState(false);
  const short = digest.startsWith("sha256:") ? `sha256:${digest.slice(7, 7 + 12)}…` : `${digest.slice(0, 19)}…`;
  return (
    <button type="button" className="digest-chip" onClick={() => setOpen(!open)} title="reveal full digest">
      {open ? <code className="digest-full">{digest}</code> : <code>{short}</code>}
    </button>
  );
}
