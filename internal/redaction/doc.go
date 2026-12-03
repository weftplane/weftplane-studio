// Package redaction applies the versioned Lens ruleset to eval data
// before any persistence and runs the canary self-check at startup.
//
// The ruleset is copied verbatim from weftplane-lens
// (internal/redact/redact.go). That pattern set is itself contract-pinned
// byte-identical with weftplane-gateway's internal/metering/metering.go
// emission hook, so studio joining the sync set must track Lens as
// upstream: a detector change lands in Lens first and is re-copied here —
// studio never forks a detector. Transcripts and eval-set bodies carry
// the ruleset version (redaction_ruleset) so history stays honest, and
// there is no raw-body path anywhere in this package: [Entry] is the
// only producer of a persistable body.
package redaction
