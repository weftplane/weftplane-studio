// Package runs is the run surface of the Studio API: manifest submit,
// run status, results, redacted transcripts, compare, and cancel. The
// route layer validates the manifest totally, clamps budgets, and
// drives the state machine; the store owns the rows. Transcripts have
// no raw path — every persist flows through the Lens ruleset pass and
// a refusal fails the case, never the run.
package runs
