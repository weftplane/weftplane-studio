// Package sandbox composes the SandboxRun custom resource and the
// sandbox namespace manifests (design-studio.md §5.1, §5.7).
//
// D-13 boundary: studio never talks to the Kubernetes API and never
// holds a kubeconfig. Composition is pure document production — the
// typed CR marshals to the exact JSON Core's service account writes on
// studio's behalf, and the namespace manifests are the reference
// documents the Operator provisions. Submission, condition polling,
// and teardown all ride Core surfaces (OQ-studio-03); nothing here
// dials anything.
//
// The CR is self-contained: the AgentDefinition rides inline (≤256 KiB
// hard limit) and the embedded bytes are hash-verified against
// spec.definitionDigest before handoff, so materialization never
// depends on studio being reachable.
package sandbox

import (
	"errors"
	"regexp"
	"time"
)

const (
	// APIVersion and Kind fix the CR group/version/kind of §5.1
	// (proposed §4.9 of design-operator.md, agents.weftplane.io/v1alpha1).
	APIVersion = "agents.weftplane.io/v1alpha1"
	Kind       = "SandboxRun"

	// CRNamespace is where the SandboxRun object files (§5.1); the
	// sandbox namespace wp-sbx-{runId} is created by the controller.
	CRNamespace = "weftplane-system"

	// AnnotationSandbox marks the CR and the namespace for the orphan
	// sweep (§5.6) and the sandbox admission context (§5.3).
	AnnotationSandbox     = "weftplane.io/sandbox"
	AnnotationSandboxTrue = "true"

	// AnnotationReleaseDigest carries the C9 candidate identity: the draft
	// revision content hash before publish, or the released digest after
	// (D-studio-11, §4.6). The Operator projects it to WP_RELEASE_DIGEST.
	AnnotationReleaseDigest = "weftplane.release.digest"

	// EgressProfile values (§5.3): the gateway allowlist always; lens
	// only when telemetry.ingest is set. No other profile exists.
	EgressGateway     = "gateway"
	EgressGatewayLens = "gateway+lens"

	// MaxDefinitionBytes is the hard inline limit on the embedded
	// AgentDefinition (§5.1); larger definitions are rejected, never
	// truncated.
	MaxDefinitionBytes = 256 << 10

	// MaxTTL is the hard ceiling on spec.ttl (§5.6: default 2 h, max
	// 8 h). expiresAt is derived Operator-side at provision and never
	// extended (§5.6) — the CR carries only the duration.
	MaxTTL = 8 * time.Hour
)

// Label keys the sandbox namespace carries (§5.7): the orphan sweep
// keys on the first; Lens queries and cost attribution on the others.
const (
	LabelSandbox   = "weftplane.io/sandbox"
	LabelWorkspace = "weftplane.io/workspace"
	LabelRunID     = "weftplane.io/run-id"
)

// Errors returned by the name helpers and Compose. Callers map them
// onto the run-failure surface; none are retryable.
var (
	ErrInvalidRunID         = errors.New("sandbox: run id is not a valid name segment")
	ErrInvalidWorkspace     = errors.New("sandbox: workspace is not a valid label value")
	ErrDefinitionMissing    = errors.New("sandbox: definition is empty")
	ErrDefinitionTooLarge   = errors.New("sandbox: definition exceeds the 256 KiB inline limit")
	ErrDefinitionNotJSON    = errors.New("sandbox: definition is not valid JSON")
	ErrInvalidDigest        = errors.New("sandbox: definitionDigest is not a sha256 digest")
	ErrInvalidReleaseDigest = errors.New("sandbox: releaseDigest is not a sha256 digest")
	ErrDigestMismatch       = errors.New("sandbox: definition does not hash to definitionDigest")
	ErrInvalidTTL           = errors.New("sandbox: ttl is not within (0, 8h]")
	ErrInvalidEgressProfile = errors.New("sandbox: egress profile inconsistent with telemetry ingest")
	ErrInvalidResources     = errors.New("sandbox: resources are incomplete")
	ErrInvalidBudget        = errors.New("sandbox: budget caps must not be negative")
)

// runIDShape is the RFC 1123 DNS-label bound the derived names must
// satisfy: the runId becomes wp-sbx-{runId} and sbx-{runId}, and a
// kube object name may only be lowercase alphanumerics and dashes.
var (
	runIDShape       = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	labelValueShape  = regexp.MustCompile(`^(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])?$`)
	digestShape      = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	maxNameSegLength = 63 - len("wp-sbx-") // the longest derived prefix
)

// validSegment reports whether s may ride inside a derived object
// name. The full name stays within the 63-char DNS label bound.
func validSegment(s string) bool {
	return s != "" && len(s) <= maxNameSegLength && runIDShape.MatchString(s)
}

// NamespaceName is the ephemeral sandbox namespace for the run
// (§5.2): wp-sbx-{runId}, created by the controller, reaped at the
// hard deadline.
func NamespaceName(runID string) (string, error) {
	if !validSegment(runID) {
		return "", ErrInvalidRunID
	}
	return "wp-sbx-" + runID, nil
}

// CRName is the SandboxRun object name: sbx-{runId} in CRNamespace.
func CRName(runID string) (string, error) {
	if !validSegment(runID) {
		return "", ErrInvalidRunID
	}
	return "sbx-" + runID, nil
}

// LeaseSecretName is the single sanctioned lease Secret (§5.3): the
// run-scoped gateway token, never a provider key (D10).
func LeaseSecretName(runID string) (string, error) {
	if !validSegment(runID) {
		return "", ErrInvalidRunID
	}
	return "wp-sbx-" + runID + "-lease", nil
}

// IngestSecretName is the operator-injected run-scoped Lens token
// Secret (§5.3), present only when telemetry.ingest is set; revoked
// at teardown.
func IngestSecretName(runID string) (string, error) {
	if !validSegment(runID) {
		return "", ErrInvalidRunID
	}
	return "wp-sbx-" + runID + "-ingest", nil
}

// NamespaceLabels are the labels the controller stamps on
// wp-sbx-{runId} (§5.7).
func NamespaceLabels(workspace, runID string) (map[string]string, error) {
	if !validSegment(runID) {
		return nil, ErrInvalidRunID
	}
	if !labelValueShape.MatchString(workspace) {
		return nil, ErrInvalidWorkspace
	}
	return map[string]string{
		LabelSandbox:   "true",
		LabelWorkspace: workspace,
		LabelRunID:     runID,
	}, nil
}
