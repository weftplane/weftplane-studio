package sandbox

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/weftplane/weftplane-studio/internal/redaction"
)

// DefaultResources are the §5.1 per-namespace ResourceQuota inputs
// applied when Input.Resources is zero.
func DefaultResources() Resources {
	return Resources{CPU: "4", Memory: "8Gi", Pods: 10}
}

// Resources are the per-namespace ResourceQuota inputs (§5.1). CPU and
// memory are Kubernetes quantities; pods is the object cap.
type Resources struct {
	CPU    string `json:"cpu"`
	Memory string `json:"memory"`
	Pods   int    `json:"pods"`
}

func (r Resources) complete() bool {
	return r.CPU != "" && r.Memory != "" && r.Pods > 0
}

// Budget carries the applied per-run spend ceilings (§5.5), matching
// the operator CRD's spec.budget: the composer receives the
// post-clamp values and emits them verbatim.
type Budget struct {
	TokenCap      int64 `json:"tokenCap"`
	CostCapMicros int64 `json:"costCapMicros"`
}

// ObjectMeta is the kube object metadata subset the composed documents
// carry.
type ObjectMeta struct {
	Name        string            `json:"name"`
	Namespace   string            `json:"namespace,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

// SandboxRun is the §5.1 CR, typed. Studio composes it; Core's service
// account is the writer; the Operator owns reconciliation and the
// entire status. Definition is the embedded AgentDefinition JSON —
// self-contained so materialization never depends on studio.
type SandboxRun struct {
	APIVersion string     `json:"apiVersion"`
	Kind       string     `json:"kind"`
	Metadata   ObjectMeta `json:"metadata"`
	Spec       Spec       `json:"spec"`
}

// Spec is the studio-authored half of the CR. ttl is the hard teardown
// deadline (§5.6: never extended, wall-clock enforced by the Operator's
// TTL controller); the Operator derives status.expiresAt at provision.
type Spec struct {
	Workspace        string          `json:"workspace"`
	Project          string          `json:"project,omitempty"`
	DefinitionDigest string          `json:"definitionDigest"`
	Definition       json.RawMessage `json:"definition"`
	TTL              string          `json:"ttl"`
	Resources        Resources       `json:"resources"`
	Budget           *Budget         `json:"budget,omitempty"`
	GatewayLease     GatewayLease    `json:"gatewayLease"`
	EgressProfile    string          `json:"egressProfile"`
	Redaction        Redaction       `json:"redaction"`
	Telemetry        Telemetry       `json:"telemetry"`
}

// GatewayLease names the Secret the run-scoped gateway token rides in
// (§5.1, §5.3) — written via Core, injected by the Operator.
type GatewayLease struct {
	SecretName string `json:"secretName"`
}

type Redaction struct {
	Ruleset int `json:"ruleset"`
}

type Telemetry struct {
	Ingest bool `json:"ingest"`
}

// Input is the compose request: everything Compose needs to emit the
// CR. Definition must be the canonical bytes whose sha256 equals
// DefinitionDigest (the draft revision hash or the published release
// digest) — Compose verifies before handoff, never re-canonicalizes.
type Input struct {
	RunID            string
	Workspace        string
	Project          string
	DefinitionDigest string
	Definition       []byte
	// ReleaseDigest is the C9 candidate identity emitted as the
	// weftplane.release.digest annotation (draft revision hash or released
	// digest). Empty omits the annotation.
	ReleaseDigest string
	TTL           time.Duration
	Resources     Resources
	// Budget is the APPLIED (post-clamp) budget — min(manifest,
	// workspace policy ceiling): the composer is pure and must not
	// know the ceiling. Zero omits spec.budget entirely; negative
	// caps fail the compose (§5.5).
	Budget           Budget
	EgressProfile    string
	TelemetryIngest  bool
	RedactionRuleset int
}

// Compose validates the input and returns the typed CR. Every
// invariant of §5.1 is enforced here: name derivation, the 256 KiB
// inline limit, the digest verification, the TTL ceiling, and the
// egress/telemetry consistency rule; §5.5 budget caps are ceilings
// and must not be negative.
func Compose(in Input) (SandboxRun, error) {
	name, err := CRName(in.RunID)
	if err != nil {
		return SandboxRun{}, err
	}
	leaseSecret, err := LeaseSecretName(in.RunID)
	if err != nil {
		return SandboxRun{}, err
	}
	if !digestShape.MatchString(in.DefinitionDigest) {
		return SandboxRun{}, fmt.Errorf("%w: %q", ErrInvalidDigest, in.DefinitionDigest)
	}
	if len(in.Definition) == 0 {
		return SandboxRun{}, ErrDefinitionMissing
	}
	if in.ReleaseDigest != "" && !digestShape.MatchString(in.ReleaseDigest) {
		return SandboxRun{}, fmt.Errorf("%w: %q", ErrInvalidReleaseDigest, in.ReleaseDigest)
	}
	if len(in.Definition) > MaxDefinitionBytes {
		return SandboxRun{}, fmt.Errorf("%w: %d > %d bytes", ErrDefinitionTooLarge, len(in.Definition), MaxDefinitionBytes)
	}
	if !json.Valid(in.Definition) {
		return SandboxRun{}, ErrDefinitionNotJSON
	}
	sum := sha256.Sum256(in.Definition)
	if "sha256:"+hex.EncodeToString(sum[:]) != in.DefinitionDigest {
		return SandboxRun{}, ErrDigestMismatch
	}
	if in.TTL <= 0 || in.TTL > MaxTTL {
		return SandboxRun{}, ErrInvalidTTL
	}
	res := in.Resources
	if res == (Resources{}) {
		res = DefaultResources()
	}
	if !res.complete() {
		return SandboxRun{}, ErrInvalidResources
	}
	if in.Budget.TokenCap < 0 || in.Budget.CostCapMicros < 0 {
		return SandboxRun{}, ErrInvalidBudget
	}
	var budget *Budget
	if in.Budget != (Budget{}) {
		b := in.Budget
		budget = &b
	}
	profile := in.EgressProfile
	if profile == "" {
		if in.TelemetryIngest {
			profile = EgressGatewayLens
		} else {
			profile = EgressGateway
		}
	}
	if (profile == EgressGatewayLens) != in.TelemetryIngest {
		return SandboxRun{}, fmt.Errorf("%w: profile %q, ingest %t", ErrInvalidEgressProfile, profile, in.TelemetryIngest)
	}
	ruleset := in.RedactionRuleset
	if ruleset == 0 {
		ruleset = redaction.RulesetVersion
	}
	if in.Workspace == "" {
		return SandboxRun{}, ErrInvalidWorkspace
	}
	// The document carries no metadata.namespace: Core writes the CR
	// into its own system namespace and refuses a client-supplied one.
	// Core's strict annotation allowlist admits the sandbox marker and the
	// C9 release-digest annotation. CRNamespace stays the derivation
	// constant for the namespace manifests and the sandbox namespace name.
	annotations := map[string]string{
		AnnotationSandbox: AnnotationSandboxTrue,
	}
	if in.ReleaseDigest != "" {
		annotations[AnnotationReleaseDigest] = in.ReleaseDigest
	}
	return SandboxRun{
		APIVersion: APIVersion,
		Kind:       Kind,
		Metadata: ObjectMeta{
			Name:        name,
			Annotations: annotations,
		},
		Spec: Spec{
			Workspace:        in.Workspace,
			Project:          in.Project,
			DefinitionDigest: in.DefinitionDigest,
			Definition:       json.RawMessage(in.Definition),
			TTL:              in.TTL.String(),
			Resources:        res,
			Budget:           budget,
			GatewayLease:     GatewayLease{SecretName: leaseSecret},
			EgressProfile:    profile,
			Redaction:        Redaction{Ruleset: ruleset},
			Telemetry:        Telemetry{Ingest: in.TelemetryIngest},
		},
	}, nil
}

// Document renders the CR as the exact JSON Core's service account
// writes. EscapeHTML is off so the embedded definition stays
// byte-identical to the verified input — the Operator's materializer
// re-hashes spec.definition against spec.definitionDigest.
func (r SandboxRun) Document() ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(r); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// ComposeDocument is Compose plus Document: hash-verified before
// handoff, in that order, in one call.
func ComposeDocument(in Input) ([]byte, error) {
	cr, err := Compose(in)
	if err != nil {
		return nil, err
	}
	return cr.Document()
}
