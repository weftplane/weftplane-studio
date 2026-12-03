// Package executor drives the §5.2 single-run lifecycle: one run from
// queued to a terminal state through provisioning, eval, and teardown.
//
// The loop is studio-side state machinery only. SandboxRun conditions
// are infra truth and are polled through Core (D-13: the studio never
// touches the Kubernetes API); the studio's own rows are eval truth.
// Phases are idempotent and re-entered from the row's current status,
// so a crash mid-run resumes honestly: recorded (case, attempt) pairs
// are skipped, an in-flight sandbox is re-polled, teardown is
// re-requested benignly.
//
// Exactly two lease exchanges happen per run: the run lease at
// provisioning (§5.2 step 2) and the judge lease the gateway client
// draws per workspace (§5.5) — the loop never exchanges again, the
// client's per-run and per-workspace caches hold the rest. Budget is
// registered once at provisioning, applied caps flow from the workspace
// ceiling clamped against the manifest proposal, and every case rides
// the judge scope (§5.5 origin attribution). Budget exhaustion — a
// gateway denial of an infer, or an adapter surfacing one — stops new
// cases, keeps already-recorded results, and lands the run failed with
// the budget-exhausted modifier and incomplete set (§4.8).
//
// Transcripts are attempt 1 only, persisted through the route layer's
// Persister: redaction gates before any row lands, and there is no raw
// column to leak into.
package executor
