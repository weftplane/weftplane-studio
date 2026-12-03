package redaction

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// credentialPatterns mirrors the gateway emission hook's deny set:
// bearer material, provider key shapes, and header-name/value pairs.
//
// Provenance: copied byte-identical from weftplane-lens
// internal/redact/redact.go — the same patterns the gateway's
// internal/metering/metering.go pins. Lens is upstream of this sync set;
// edit there first, re-copy here byte-identically (see package doc).
var credentialPatterns = regexp.MustCompile(
	`(?i)(bearer\s+[a-z0-9._\-]{8,})` +
		`|(x-api-key\s*[:=]\s*\S+)` +
		`|(api-key\s*[:=]\s*\S+)` +
		`|(sk-ant-[a-z0-9\-]{8,})` +
		`|(sk-proj-[a-zA-Z0-9_\-]{8,})` +
		`|(sk-svcacct-[a-zA-Z0-9_\-]{8,})` +
		`|(sk-[a-zA-Z0-9]{16,})` +
		`|(authorization\s*[:=]\s*\S+)`,
)

// Sentinel replaces scrubbed material (verbatim with the Lens ruleset).
const Sentinel = "[REDACTED]"

// RulesetVersion is the ruleset this build carries. It is stamped on
// transcript rows (redaction_ruleset) and eval-set bodies so a row can
// never claim a pass that did not run.
const RulesetVersion = 1

// Data classes carried on an eval case (openapi EvalCase.dataClass).
const (
	DataClassPublic    = "public"
	DataClassInternal  = "internal"
	DataClassSensitive = "sensitive"
)

// String removes credential-shaped substrings, reporting whether
// anything was scrubbed. Verbatim copy of the Lens entry point.
func String(s string) (string, bool) {
	out := credentialPatterns.ReplaceAllString(s, Sentinel)
	return out, out != s
}

// Redact is studio's entry point for grader prose and eval-set case
// bodies: every persisted free-text field passes through it.
func Redact(body string) (string, bool) { return String(body) }

// Carried reports whether the ruleset version is compiled into this
// build. Persisting a row under a ruleset the build does not carry would
// stamp a pass that never ran, so callers refuse instead.
func Carried(ruleset int) bool { return ruleset == RulesetVersion }

// Errors returned by Entry. Errors.Is-able so callers can fail a run
// case with the specific refusal.
var (
	ErrRulesetNotCarried = errors.New("redaction: ruleset not carried by this build")
	ErrDataClass         = errors.New("redaction: unknown data class")
)

// Entry is the single path to a persistable transcript-style body: it
// applies the ruleset pass and the per-message cap, and refuses rather
// than persist under a ruleset the build does not carry or for a data
// class it does not know. There is no raw-body path — a caller that
// cannot get a redacted body must fail the run case, never persist.
// cap <= 0 applies no cap (eval-set bodies are bounded by the inline
// limit instead).
func Entry(ruleset int, dataClass, body string, cap int) (bodyRedacted string, charCount int, truncated bool, err error) {
	if !Carried(ruleset) {
		return "", 0, false, ErrRulesetNotCarried
	}
	switch dataClass {
	case DataClassPublic, DataClassInternal, DataClassSensitive:
	default:
		return "", 0, false, fmt.Errorf("%w: %q", ErrDataClass, dataClass)
	}
	out, _ := String(body)
	out, truncated = truncate(out, cap)
	return out, utf8.RuneCountInString(out), truncated, nil
}

// truncate cuts s to cap bytes on a rune boundary.
func truncate(s string, cap int) (string, bool) {
	if cap <= 0 || len(s) <= cap {
		return s, false
	}
	cut := cap
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

// canary is one planted credential: the ruleset must remove secret and
// emit the sentinel. The vectors are the Lens test corpus (internal/redact
// redact_test.go) so a divergence from upstream fails startup.
type canary struct {
	name   string
	body   string
	secret string
}

var canaries = []canary{
	{"bearer", "auth: Bearer abc123def456", "Bearer abc123def456"},
	{"x-api-key", "x-api-key: sklive12345", "x-api-key: sklive12345"},
	{"api-key", "api-key = 1234567890abcdef", "api-key = 1234567890abcdef"},
	{"sk-ant", "call with sk-ant-api03-xyz", "sk-ant-api03-xyz"},
	{"sk-generic", "key sk-abcdefghijklmnop", "sk-abcdefghijklmnop"},
	{"sk-proj", "key sk-proj-T3blXs9Rz3nSgHP4CMetdZvukLuh4tFb4CzmJpEU", "sk-proj-T3blXs9Rz3nSgHP4CMetdZvukLuh4tFb4CzmJpEU"},
	{"sk-svcacct", "key sk-svcacct-abcdEFGH-ijkl_MNOpqrst-UVWXYZ0123", "sk-svcacct-abcdEFGH-ijkl_MNOpqrst-UVWXYZ0123"},
	{"authorization", "authorization: Basic dXNlcjpwYXNz", "authorization: Basic dXNlcjpwYXNz"},
}

var benign = []string{
	"req-1",
	"5b8efff798038103d269b6d846380b6a",
	"claude-haiku-5-5 via gateway",
	"release sre-assistant@1.2.0",
	"sk-proj-short",
	"",
}

// SelfCheck plants canary credentials, asserts the ruleset scrubs every
// one and passes benign text through untouched, and runs at startup
// (canary verification): a failure means the compiled ruleset diverged
// from the Lens corpus — refuse to serve rather than persist unredacted
// data.
func SelfCheck() error {
	for _, c := range canaries {
		out, hit := String(c.body)
		if !hit {
			return fmt.Errorf("redaction: self-check canary %q produced no scrub", c.name)
		}
		if !strings.Contains(out, Sentinel) {
			return fmt.Errorf("redaction: self-check canary %q missing sentinel: %q", c.name, out)
		}
		if strings.Contains(strings.ToLower(out), strings.ToLower(c.secret)) {
			return fmt.Errorf("redaction: self-check canary %q survived: %q", c.name, out)
		}
	}
	for _, b := range benign {
		out, hit := String(b)
		if hit || out != b {
			return fmt.Errorf("redaction: self-check scrubbed benign text %q", b)
		}
	}
	return nil
}
