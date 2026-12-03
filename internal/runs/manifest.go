// Manifest parsing and validation (§4.4). The manifest is the complete,
// auditable specification of a run and is validated totally before a run
// row exists: unknown fields reject, grader ids must be built-in, the
// cited eval-set version must exist and be published, and sensitive
// cases demand the acknowledgment flag. Gateway fields are not trusted
// client input: the lease audience is ignored (derived from the
// allocated runId at provision time) and budget caps are clamped to the
// workspace ceiling — the applied caps ride the run record while the
// manifest itself is stored verbatim.
package runs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/weftplane/weftplane-studio/internal/grading"
	"github.com/weftplane/weftplane-studio/internal/redaction"
)

// RunManifest is the typed view of the accepted manifest. Only the
// fields the route layer acts on are typed; the verbatim bytes ride the
// run row.
type RunManifest struct {
	ManifestID        string          `json:"manifestId,omitempty"`
	Workspace         string          `json:"workspace,omitempty"`
	Candidate         CandidateRef    `json:"candidate"`
	Baseline          *CandidateRef   `json:"baseline,omitempty"`
	EvalSet           EvalSetRef      `json:"evalSet"`
	Graders           []string        `json:"graders"`
	ModelProfile      json.RawMessage `json:"modelProfile,omitempty"`
	Gateway           *GatewayBlock   `json:"gateway,omitempty"`
	Execution         *ExecutionBlock `json:"execution,omitempty"`
	Redaction         *RedactionBlock `json:"redaction,omitempty"`
	AckSensitiveCases bool            `json:"ackSensitiveCases"`
}

// CandidateRef is exactly one of a draft revision or a release digest.
type CandidateRef struct {
	DraftRevision string `json:"draftRevision,omitempty"`
	ReleaseDigest string `json:"releaseDigest,omitempty"`
}

// Ref returns the resolved candidate reference.
func (c CandidateRef) Ref() string {
	if c.DraftRevision != "" {
		return c.DraftRevision
	}
	return c.ReleaseDigest
}

// EvalSetRef cites a frozen eval-set version.
type EvalSetRef struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
}

// GatewayBlock mirrors the manifest's gateway section. LeaseAudience is
// carried but never read: the audience is derived from the allocated
// runId at provision time.
type GatewayBlock struct {
	LeaseAudience string       `json:"leaseAudience,omitempty"`
	Budget        *BudgetBlock `json:"budget,omitempty"`
}

// BudgetBlock is a client-proposed budget; the applied caps are the
// clamp of these against the workspace ceiling.
type BudgetBlock struct {
	TokenCap      int64  `json:"tokenCap,omitempty"`
	CostCapMicros int64  `json:"costCapMicros,omitempty"`
	Currency      string `json:"currency,omitempty"`
}

// ExecutionBlock carries the eval-protocol knobs. Defaults apply when
// absent: concurrency 4, caseTimeout 120s, repeats 1.
type ExecutionBlock struct {
	Concurrency int    `json:"concurrency,omitempty"`
	CaseTimeout string `json:"caseTimeout,omitempty"`
	Repeats     int    `json:"repeats,omitempty"`
}

// RedactionBlock carries the ruleset stamp and the transcript opt-in.
type RedactionBlock struct {
	Ruleset          int   `json:"ruleset,omitempty"`
	StoreTranscripts *bool `json:"storeTranscripts,omitempty"`
}

// Ruleset returns the manifest's ruleset, defaulting to the build's.
func (r *RedactionBlock) RulesetOrDefault() int {
	if r == nil || r.Ruleset == 0 {
		return redaction.RulesetVersion
	}
	return r.Ruleset
}

// StoreTranscriptsOrDefault reports whether transcripts are stored,
// defaulting to true.
func (r *RedactionBlock) StoreTranscriptsOrDefault() bool {
	if r == nil || r.StoreTranscripts == nil {
		return true
	}
	return *r.StoreTranscripts
}

// fieldError is one field-level validation entry; Pointer is a JSON
// pointer into the request body.
type fieldError struct {
	Pointer string `json:"pointer"`
	Message string `json:"message"`
}

func (e fieldError) Error() string { return e.Pointer + ": " + e.Message }

// parseManifest strictly decodes and validates a submitted manifest.
// It returns the typed view plus every field-level violation; an empty
// slice means the manifest is acceptable.
func parseManifest(raw []byte) (*RunManifest, []fieldError) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, []fieldError{{Pointer: "", Message: "request body is not a valid JSON object"}}
	}

	var errs []fieldError
	fail := func(pointer, format string, args ...any) {
		errs = append(errs, fieldError{Pointer: pointer, Message: fmt.Sprintf(format, args...)})
	}

	for _, k := range unknownKeys(root, manifestRootKeys) {
		fail("/"+k, "unknown field")
	}

	m := &RunManifest{}
	if raw, ok := root["manifestId"]; ok && string(raw) != "null" {
		if s, ok := decodeString(raw); ok {
			m.ManifestID = s
			if !uuidShape(s) {
				fail("/manifestId", "must be a UUID")
			}
		} else {
			fail("/manifestId", "must be a string")
		}
	}
	if raw, ok := root["workspace"]; ok && string(raw) != "null" {
		if s, ok := decodeString(raw); ok {
			m.Workspace = s
		} else {
			fail("/workspace", "must be a string")
		}
	}

	m.Candidate = parseCandidate(root["candidate"], "/candidate", fail)
	if raw, ok := root["baseline"]; ok && string(raw) != "null" && len(raw) > 0 {
		m.Baseline = &CandidateRef{}
		*m.Baseline = parseCandidate(raw, "/baseline", fail)
	}

	evalSet, ok := root["evalSet"]
	switch {
	case !ok || len(evalSet) == 0 || string(evalSet) == "null":
		fail("/evalSet", "evalSet is required")
	default:
		var obj map[string]json.RawMessage
		if json.Unmarshal(evalSet, &obj) != nil {
			fail("/evalSet", "must be an object")
		} else {
			for _, k := range unknownKeys(obj, map[string]bool{"id": true, "version": true}) {
				fail("/evalSet/"+k, "unknown field")
			}
			if idRaw, ok := obj["id"]; ok {
				if s, ok := decodeString(idRaw); ok {
					m.EvalSet.ID = s
					if !uuidShape(s) {
						fail("/evalSet/id", "must be a UUID")
					}
				} else {
					fail("/evalSet/id", "must be a string")
				}
			} else {
				fail("/evalSet/id", "id is required")
			}
			if vRaw, ok := obj["version"]; ok {
				if v, ok := decodeInt(vRaw); ok {
					m.EvalSet.Version = v
					if v < 1 {
						fail("/evalSet/version", "must be a positive integer")
					}
				} else {
					fail("/evalSet/version", "must be an integer")
				}
			} else {
				fail("/evalSet/version", "version is required")
			}
		}
	}

	if gradersRaw, ok := root["graders"]; ok {
		var graders []json.RawMessage
		if json.Unmarshal(gradersRaw, &graders) != nil {
			fail("/graders", "must be an array of grader ids")
		} else {
			for i, g := range graders {
				s, ok := decodeString(g)
				if !ok {
					fail("/graders/"+strconv.Itoa(i), "must be a grader id string")
					continue
				}
				m.Graders = append(m.Graders, s)
				if !grading.IsBuiltIn(s) {
					fail("/graders/"+strconv.Itoa(i), "unknown grader: %s", s)
				}
			}
		}
	} else {
		fail("/graders", "graders is required")
	}

	if raw, ok := root["modelProfile"]; ok && string(raw) != "null" && len(raw) > 0 {
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil {
			fail("/modelProfile", "must be an object")
		} else {
			for _, k := range unknownKeys(obj, map[string]bool{"name": true, "overrides": true}) {
				fail("/modelProfile/"+k, "unknown field")
			}
		}
		m.ModelProfile = raw
	}

	if raw, ok := root["gateway"]; ok && string(raw) != "null" && len(raw) > 0 {
		m.Gateway = parseGateway(raw, fail)
	}

	if raw, ok := root["execution"]; ok && string(raw) != "null" && len(raw) > 0 {
		m.Execution = parseExecution(raw, fail)
	}

	if raw, ok := root["redaction"]; ok && string(raw) != "null" && len(raw) > 0 {
		m.Redaction = parseRedaction(raw, fail)
	}

	if raw, ok := root["ackSensitiveCases"]; ok && string(raw) != "null" {
		if v, ok := decodeBool(raw); ok {
			m.AckSensitiveCases = v
		} else {
			fail("/ackSensitiveCases", "must be a boolean")
		}
	}

	return m, errs
}

var manifestRootKeys = map[string]bool{
	"manifestId": true, "workspace": true, "candidate": true, "baseline": true,
	"evalSet": true, "graders": true, "modelProfile": true, "gateway": true,
	"execution": true, "redaction": true, "ackSensitiveCases": true,
}

func parseCandidate(raw json.RawMessage, ptr string, fail func(string, string, ...any)) CandidateRef {
	var c CandidateRef
	if len(raw) == 0 || string(raw) == "null" {
		fail(ptr, "candidate is required")
		return c
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		fail(ptr, "must be an object")
		return c
	}
	for _, k := range unknownKeys(obj, map[string]bool{"draftRevision": true, "releaseDigest": true}) {
		fail(ptr+"/"+k, "unknown field")
	}
	if v, ok := obj["draftRevision"]; ok && string(v) != "null" {
		if s, ok := decodeString(v); ok {
			c.DraftRevision = s
		} else {
			fail(ptr+"/draftRevision", "must be a digest string")
		}
	}
	if v, ok := obj["releaseDigest"]; ok && string(v) != "null" {
		if s, ok := decodeString(v); ok {
			c.ReleaseDigest = s
		} else {
			fail(ptr+"/releaseDigest", "must be a digest string")
		}
	}
	switch {
	case c.DraftRevision != "" && c.ReleaseDigest != "":
		fail(ptr, "exactly one of draftRevision or releaseDigest is required")
	case c.DraftRevision != "":
		if !digestShape.MatchString(c.DraftRevision) {
			fail(ptr+"/draftRevision", "must be a sha256 digest")
		}
	case c.ReleaseDigest != "":
		if !digestShape.MatchString(c.ReleaseDigest) {
			fail(ptr+"/releaseDigest", "must be a sha256 digest")
		}
	default:
		fail(ptr, "exactly one of draftRevision or releaseDigest is required")
	}
	return c
}

func parseGateway(raw json.RawMessage, fail func(string, string, ...any)) *GatewayBlock {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		fail("/gateway", "must be an object")
		return nil
	}
	for _, k := range unknownKeys(obj, map[string]bool{"leaseAudience": true, "budget": true}) {
		fail("/gateway/"+k, "unknown field")
	}
	g := &GatewayBlock{}
	if raw, ok := obj["leaseAudience"]; ok && string(raw) != "null" {
		// Not trusted client input: type-checked, then ignored. The
		// audience is derived from the allocated runId at provision time.
		if _, ok := decodeString(raw); !ok {
			fail("/gateway/leaseAudience", "must be a string")
		}
	}
	if raw, ok := obj["budget"]; ok && string(raw) != "null" && len(raw) > 0 {
		var bobj map[string]json.RawMessage
		if json.Unmarshal(raw, &bobj) != nil {
			fail("/gateway/budget", "must be an object")
		} else {
			for _, k := range unknownKeys(bobj, map[string]bool{"tokenCap": true, "costCapMicros": true, "currency": true}) {
				fail("/gateway/budget/"+k, "unknown field")
			}
			b := &BudgetBlock{}
			if v, ok := bobj["tokenCap"]; ok && string(v) != "null" {
				if n, ok := decodeInt(v); ok {
					b.TokenCap = int64(n)
					if n < 1 {
						fail("/gateway/budget/tokenCap", "must be a positive integer")
					}
				} else {
					fail("/gateway/budget/tokenCap", "must be an integer")
				}
			}
			if v, ok := bobj["costCapMicros"]; ok && string(v) != "null" {
				if n, ok := decodeInt(v); ok {
					b.CostCapMicros = int64(n)
					if n < 1 {
						fail("/gateway/budget/costCapMicros", "must be a positive integer")
					}
				} else {
					fail("/gateway/budget/costCapMicros", "must be an integer")
				}
			}
			if v, ok := bobj["currency"]; ok && string(v) != "null" {
				if s, ok := decodeString(v); ok {
					b.Currency = s
				} else {
					fail("/gateway/budget/currency", "must be a string")
				}
			}
			g.Budget = b
		}
	}
	return g
}

func parseExecution(raw json.RawMessage, fail func(string, string, ...any)) *ExecutionBlock {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		fail("/execution", "must be an object")
		return nil
	}
	for _, k := range unknownKeys(obj, map[string]bool{"concurrency": true, "caseTimeout": true, "repeats": true}) {
		fail("/execution/"+k, "unknown field")
	}
	e := &ExecutionBlock{}
	if v, ok := obj["concurrency"]; ok && string(v) != "null" {
		if n, ok := decodeInt(v); ok {
			e.Concurrency = n
			if n < 1 || n > maxRunConcurrency {
				fail("/execution/concurrency", "must be between 1 and %d", maxRunConcurrency)
			}
		} else {
			fail("/execution/concurrency", "must be an integer")
		}
	}
	if v, ok := obj["caseTimeout"]; ok && string(v) != "null" {
		if s, ok := decodeString(v); ok {
			e.CaseTimeout = s
			if d, err := time.ParseDuration(s); err != nil || d <= 0 {
				fail("/execution/caseTimeout", "must be a positive duration")
			}
		} else {
			fail("/execution/caseTimeout", "must be a duration string")
		}
	}
	if v, ok := obj["repeats"]; ok && string(v) != "null" {
		if n, ok := decodeInt(v); ok {
			e.Repeats = n
			if n < 1 {
				fail("/execution/repeats", "must be a positive integer")
			}
		} else {
			fail("/execution/repeats", "must be an integer")
		}
	}
	return e
}

func parseRedaction(raw json.RawMessage, fail func(string, string, ...any)) *RedactionBlock {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		fail("/redaction", "must be an object")
		return nil
	}
	for _, k := range unknownKeys(obj, map[string]bool{"ruleset": true, "storeTranscripts": true}) {
		fail("/redaction/"+k, "unknown field")
	}
	r := &RedactionBlock{}
	if v, ok := obj["ruleset"]; ok && string(v) != "null" {
		if n, ok := decodeInt(v); ok {
			r.Ruleset = n
		} else {
			fail("/redaction/ruleset", "must be an integer")
		}
	}
	if v, ok := obj["storeTranscripts"]; ok && string(v) != "null" {
		if b, ok := decodeBool(v); ok {
			r.StoreTranscripts = &b
		} else {
			fail("/redaction/storeTranscripts", "must be a boolean")
		}
	}
	return r
}

// validateManifestRules applies the checks that need collaborators: the
// ruleset must be carried by this build (persisting under a ruleset the
// build does not carry would stamp a pass that never ran) and the
// graders list must not be empty.
func validateManifestRules(m *RunManifest) []fieldError {
	var errs []fieldError
	if len(m.Graders) == 0 {
		errs = append(errs, fieldError{Pointer: "/graders", Message: "at least one grader is required"})
	}
	if m.Redaction != nil && m.Redaction.Ruleset != 0 && !redaction.Carried(m.Redaction.Ruleset) {
		errs = append(errs, fieldError{Pointer: "/redaction/ruleset",
			Message: "redaction ruleset is not carried by this deployment"})
	}
	return errs
}

// Limits carries the workspace policy ceilings the manifest clamps
// against (§4.4: effective caps are min(manifest, ceiling) per the
// budget fail-closed rule).
type Limits struct {
	TokenCap      int64
	CostCapMicros int64
}

// platformLimits is the default ceiling set, matching the deployment
// config defaults; the wiring layer overrides with the real policy.
func platformLimits() Limits {
	return Limits{TokenCap: 200_000, CostCapMicros: 5_000_000}
}

// AppliedBudget is the clamped caps actually enforced.
type AppliedBudget struct {
	TokenCap      int64 `json:"tokenCap"`
	CostCapMicros int64 `json:"costCapMicros"`
}

// clampBudget applies min(manifest, ceiling): a cap the manifest omits
// defaults to the ceiling itself — the workspace policy is the cap.
func clampBudget(m *RunManifest, limits Limits) AppliedBudget {
	apply := func(requested, ceiling int64) int64 {
		if requested <= 0 || requested > ceiling {
			return ceiling
		}
		return requested
	}
	out := AppliedBudget{TokenCap: limits.TokenCap, CostCapMicros: limits.CostCapMicros}
	if m.Gateway != nil && m.Gateway.Budget != nil {
		out.TokenCap = apply(m.Gateway.Budget.TokenCap, limits.TokenCap)
		out.CostCapMicros = apply(m.Gateway.Budget.CostCapMicros, limits.CostCapMicros)
	}
	return out
}

// versionCases is the sliver of a stored eval-set version body the run
// surface reads: case ids, data classes, and tags.
type versionCases struct {
	Cases []struct {
		CaseID    string   `json:"caseId"`
		DataClass string   `json:"dataClass"`
		Tags      []string `json:"tags"`
	} `json:"cases"`
}

func parseVersionCases(body []byte) (versionCases, error) {
	var v versionCases
	if len(body) == 0 {
		return v, nil
	}
	err := json.Unmarshal(body, &v)
	return v, err
}

// hasSensitiveCase reports whether the version body carries a case whose
// dataClass is sensitive; such cases demand the per-run acknowledgment.
func hasSensitiveCase(body []byte) (bool, error) {
	v, err := parseVersionCases(body)
	if err != nil {
		return false, err
	}
	for _, c := range v.Cases {
		if c.DataClass == redaction.DataClassSensitive {
			return true, nil
		}
	}
	return false, nil
}

// caseTags maps caseId → tags from a stored version body (the delta
// report's per-tag counts).
func caseTags(body []byte) map[string][]string {
	v, err := parseVersionCases(body)
	if err != nil {
		return nil
	}
	tags := map[string][]string{}
	for _, c := range v.Cases {
		if len(c.Tags) > 0 {
			tags[c.CaseID] = c.Tags
		}
	}
	return tags
}

func unknownKeys(obj map[string]json.RawMessage, known map[string]bool) []string {
	var out []string
	for k := range obj {
		if !known[k] {
			out = append(out, k)
		}
	}
	return out
}

func decodeString(raw json.RawMessage) (string, bool) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false
	}
	return s, true
}

func decodeInt(raw json.RawMessage) (int, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var n json.Number
	if err := dec.Decode(&n); err != nil {
		return 0, false
	}
	v, err := n.Int64()
	if err != nil {
		return 0, false
	}
	return int(v), true
}

func decodeBool(raw json.RawMessage) (bool, bool) {
	var b bool
	if err := json.Unmarshal(raw, &b); err != nil {
		return false, false
	}
	return b, true
}
