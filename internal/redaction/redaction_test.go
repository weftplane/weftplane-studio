package redaction

import (
	"errors"
	"strings"
	"testing"
)

// lensPattern is the ruleset string exactly as it appears in
// weftplane-lens internal/redact/redact.go. The compiled pattern must
// equal it byte-for-byte: any "improvement" here is a fork of the
// detector set and breaks the sync-set contract.
const lensPattern = `(?i)(bearer\s+[a-z0-9._\-]{8,})` +
	`|(x-api-key\s*[:=]\s*\S+)` +
	`|(api-key\s*[:=]\s*\S+)` +
	`|(sk-ant-[a-z0-9\-]{8,})` +
	`|(sk-proj-[a-zA-Z0-9_\-]{8,})` +
	`|(sk-svcacct-[a-zA-Z0-9_\-]{8,})` +
	`|(sk-[a-zA-Z0-9]{16,})` +
	`|(authorization\s*[:=]\s*\S+)`

func TestPatternByteIdenticalWithLens(t *testing.T) {
	if got := credentialPatterns.String(); got != lensPattern {
		t.Fatalf("pattern diverged from lens:\n got: %s\nwant: %s", got, lensPattern)
	}
}

func TestStringParityWithLensVectors(t *testing.T) {
	cases := []struct{ name, in, substr string }{
		{"bearer", "auth: Bearer abc123def456", "[REDACTED]"},
		{"x-api-key", "x-api-key: sklive12345", "[REDACTED]"},
		{"api-key", "api-key = 1234567890abcdef", "[REDACTED]"},
		{"sk-ant", "call with sk-ant-api03-xyz", "[REDACTED]"},
		{"sk-generic", "key sk-abcdefghijklmnop", "[REDACTED]"},
		{"sk-proj", "key sk-proj-T3blXs9Rz3nSgHP4CMetdZvukLuh4tFb4CzmJpEU", "[REDACTED]"},
		{"sk-svcacct", "key sk-svcacct-abcdEFGH-ijkl_MNOpqrst-UVWXYZ0123", "[REDACTED]"},
		{"authorization", "authorization: Basic dXNlcjpwYXNz", "[REDACTED]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, hit := String("prefix " + c.in + " suffix")
			if !hit {
				t.Fatalf("no hit for %q", c.in)
			}
			if !strings.Contains(out, c.substr) {
				t.Fatalf("sentinel missing: %q", out)
			}
			if strings.Contains(strings.ToLower(out), strings.ToLower(c.in)) {
				t.Fatalf("credential survived: %q", out)
			}
		})
	}
}

func TestStringLeavesBenignText(t *testing.T) {
	benign := []string{
		"req-1",
		"5b8efff798038103d269b6d846380b6a",
		"claude-haiku-5-5 via gateway",
		"release sre-assistant@1.2.0",
		"sk-proj-short",
		"",
	}
	for _, s := range benign {
		out, hit := String(s)
		if hit || out != s {
			t.Fatalf("scrubbed benign text %q → %q (hit=%v)", s, out, hit)
		}
	}
}

func TestSelfCheck(t *testing.T) {
	if err := SelfCheck(); err != nil {
		t.Fatalf("self-check: %v", err)
	}
}

func TestEntryRefusesUncarriedRuleset(t *testing.T) {
	for _, ruleset := range []int{0, 2, -1} {
		_, _, _, err := Entry(ruleset, DataClassSensitive, "auth: Bearer abc123def456", 0)
		if !errors.Is(err, ErrRulesetNotCarried) {
			t.Fatalf("ruleset %d: want ErrRulesetNotCarried, got %v", ruleset, err)
		}
	}
	if !Carried(RulesetVersion) {
		t.Fatal("carried ruleset reported uncarried")
	}
}

func TestEntryRefusesUnknownDataClass(t *testing.T) {
	_, _, _, err := Entry(RulesetVersion, "secret", "x", 0)
	if !errors.Is(err, ErrDataClass) {
		t.Fatalf("want ErrDataClass, got %v", err)
	}
}

func TestEntrySensitiveCaseNeverPersistsCredential(t *testing.T) {
	for _, c := range canaries {
		out, n, trunc, err := Entry(RulesetVersion, DataClassSensitive, c.body, 0)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if trunc {
			t.Fatalf("%s: unexpected truncation", c.name)
		}
		if !strings.Contains(out, Sentinel) {
			t.Fatalf("%s: sentinel missing: %q", c.name, out)
		}
		if strings.Contains(strings.ToLower(out), strings.ToLower(c.secret)) {
			t.Fatalf("%s: credential would persist unredacted: %q", c.name, out)
		}
		if n <= 0 {
			t.Fatalf("%s: char count %d", c.name, n)
		}
	}
}

func TestEntryCapTruncatesOnRuneBoundary(t *testing.T) {
	body := "café " + strings.Repeat("x", 40)
	out, n, trunc, err := Entry(RulesetVersion, DataClassInternal, body, 6)
	if err != nil {
		t.Fatalf("entry: %v", err)
	}
	if !trunc {
		t.Fatal("want truncated")
	}
	if len(out) > 6 {
		t.Fatalf("cap exceeded: %d bytes %q", len(out), out)
	}
	if n != 5 || out != "café " {
		t.Fatalf("rune-boundary cut wrong: %q n=%d", out, n)
	}
}

func TestEntryCutNeverSplitsSentinel(t *testing.T) {
	// The cap must never split a [REDACTED] sentinel: redaction runs
	// before the cut.
	body := strings.Repeat("auth: Bearer abc123def456 ", 4000)
	out, _, trunc, err := Entry(RulesetVersion, DataClassSensitive, body, 32)
	if err != nil {
		t.Fatalf("entry: %v", err)
	}
	if !trunc {
		t.Fatal("want truncated")
	}
	if !strings.HasPrefix(out, "auth: [RED") {
		t.Fatalf("cut mid-sentinel: %q", out)
	}
	if strings.Contains(strings.ToLower(out), "abc123def456") {
		t.Fatalf("credential survived: %q", out)
	}
}
