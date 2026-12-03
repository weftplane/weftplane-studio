// Package sandbox composes the SandboxRun custom resource and the
// sandbox namespace manifests as documents for Core to write
// (design-studio.md §5.1, §5.7) — studio never holds a kubeconfig
// (D-13) and Core's service account is the writer (OQ-studio-03).
// Submission, condition polling, and teardown ride those pending Core
// surfaces; this package owns the document shapes, the 256 KiB inline
// limit with hash verification, the hard TTL bound, and the name/label
// derivation both parties key on.
package sandbox
