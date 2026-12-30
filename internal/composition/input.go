// Draft-input parsing and validation: pin matrix, referral-list
// coherence, and the values reference convention. Digest-shape failures
// are 422 studio-pin-invalid naming the piece; structural failures are
// 400 invalid-input.
package composition

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

var digestShape = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

// digestExternal marks an unresolved external piece: the sentinel rides
// tool referrals with a provenance URI; the digest is never
// publisher-supplied.
const digestExternal = "sha256:external"

const (
	kindTool     = "tool"
	kindMCP      = "mcp"
	kindSkill    = "skill"
	kindPrompt   = "prompt"
	kindSubAgent = "subAgent"
)

var pieceKinds = map[string]bool{
	kindTool: true, kindMCP: true, kindSkill: true, kindPrompt: true, kindSubAgent: true,
}

// listKinds encodes that the four referral lists are complete: an mcp
// piece rides the tools list (its allowlist check belongs to the
// validating webhook, not to this schema).
var listKinds = map[string]map[string]bool{
	"tools":     {kindTool: true, kindMCP: true},
	"skills":    {kindSkill: true},
	"prompts":   {kindPrompt: true},
	"subAgents": {kindSubAgent: true},
}

var policyStates = map[string]bool{"clear": true, "pending": true}

type inputError struct {
	Status int
	Type   string
	Detail string
	Piece  *namedPiece
}

func (e *inputError) Error() string { return e.Detail }

func badInput(format string, args ...any) *inputError {
	return &inputError{Status: 400, Type: "invalid-input", Detail: fmt.Sprintf(format, args...)}
}

func pinInvalid(reason string, kind, name, digest string) *inputError {
	return &inputError{
		Status: 422, Type: "studio-pin-invalid",
		Detail: "referral does not pin a resolvable digest",
		Piece:  &namedPiece{Kind: kind, Name: name, Digest: digest, Reason: reason},
	}
}

type draftEnvelope struct {
	Name        *string         `json:"name"`
	Base        json.RawMessage `json:"base"`
	Values      json.RawMessage `json:"values"`
	EvalSetRefs json.RawMessage `json:"eval_set_refs"`
}

type baseEnvelope struct {
	ModelProfile json.RawMessage   `json:"modelProfile"`
	Instructions json.RawMessage   `json:"instructions"`
	Tools        []json.RawMessage `json:"tools"`
	Skills       []json.RawMessage `json:"skills"`
	Prompts      []json.RawMessage `json:"prompts"`
	SubAgents    []json.RawMessage `json:"subAgents"`
}

type referralPiece struct {
	Kind           string  `json:"kind"`
	Name           string  `json:"name"`
	Digest         string  `json:"digest"`
	ResolvedAt     string  `json:"resolved_at"`
	PolicyState    string  `json:"policy_state"`
	SourceReferral *string `json:"source_referral"`
}

type modelProfileEnvelope struct {
	Ref    *referralPiece  `json:"ref"`
	Inline json.RawMessage `json:"inline"`
}

// parsedInput is a validated draft body with its referral pieces kept
// verbatim: the revision hash covers base+values+pieces exactly as
// serialized (design-studio.md §3.3), so nothing is normalized away.
type parsedInput struct {
	Name         string
	Base         json.RawMessage
	Values       json.RawMessage
	EvalSetRefs  json.RawMessage
	Pieces       []json.RawMessage
	PolicyStates []string
}

// allClear reports whether every referral piece is policy-clear (the
// draft state machine's draft→ready transition).
func (in *parsedInput) allClear() bool {
	for _, s := range in.PolicyStates {
		if s != "clear" {
			return false
		}
	}
	return true
}

func parseDraftInput(raw []byte) (*parsedInput, error) {
	var env draftEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, badInput("request body is not a valid JSON object")
	}
	if env.Name == nil || strings.TrimSpace(*env.Name) == "" {
		return nil, badInput("name is required")
	}
	if len(env.Base) == 0 {
		return nil, badInput("base is required")
	}
	var base baseEnvelope
	if err := json.Unmarshal(env.Base, &base); err != nil {
		return nil, badInput("base must be an object")
	}
	if err := validateModelProfile(base.ModelProfile); err != nil {
		return nil, err
	}
	if err := validateInstructions(base.Instructions); err != nil {
		return nil, err
	}
	if total := len(base.Tools) + len(base.Skills) + len(base.Prompts) + len(base.SubAgents); total > MaxReferrals {
		return nil, badInput("referral count %d exceeds maximum of %d across tools, skills, prompts, and subAgents", total, MaxReferrals)
	}

	in := &parsedInput{Name: *env.Name, Base: env.Base, Values: env.Values, EvalSetRefs: env.EvalSetRefs}
	for list, entries := range map[string][]json.RawMessage{
		"tools": base.Tools, "skills": base.Skills, "prompts": base.Prompts, "subAgents": base.SubAgents,
	} {
		for i, entry := range entries {
			if err := validatePiece(list, i, entry, in); err != nil {
				return nil, err
			}
		}
	}
	if err := validateValues(env.Values); err != nil {
		return nil, err
	}
	if err := validateEvalSetRefs(env.EvalSetRefs); err != nil {
		return nil, err
	}
	return in, nil
}

func validateModelProfile(raw json.RawMessage) error {
	if len(raw) == 0 {
		return badInput("base.modelProfile is required")
	}
	var mp modelProfileEnvelope
	if err := json.Unmarshal(raw, &mp); err != nil {
		return badInput("base.modelProfile must be an object with a ref or inline profile")
	}
	hasInline := len(mp.Inline) > 0 && string(mp.Inline) != "null"
	if mp.Ref != nil && hasInline {
		return badInput("base.modelProfile must carry either ref or inline, not both")
	}
	if hasInline {
		var inline struct {
			Provider string `json:"provider"`
			Model    string `json:"model"`
		}
		if err := json.Unmarshal(mp.Inline, &inline); err != nil {
			return badInput("base.modelProfile.inline must be an object with provider and model")
		}
		if strings.TrimSpace(inline.Provider) == "" || strings.TrimSpace(inline.Model) == "" {
			return badInput("base.modelProfile.inline requires non-empty provider and model")
		}
		return nil
	}
	if mp.Ref == nil {
		return badInput("base.modelProfile.ref is required")
	}
	if mp.Ref.Kind != kindPrompt {
		return badInput("base.modelProfile.ref.kind must be %q", kindPrompt)
	}
	if strings.TrimSpace(mp.Ref.Name) == "" {
		return badInput("base.modelProfile.ref.name is required")
	}
	if !validReferralName(mp.Ref.Name) {
		return badInput("base.modelProfile.ref.name %q is invalid: must be 3-63 characters matching [a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?", mp.Ref.Name)
	}
	if !digestShape.MatchString(mp.Ref.Digest) {
		return pinInvalid("model profile referral must pin a sha256 digest", mp.Ref.Kind, mp.Ref.Name, mp.Ref.Digest)
	}
	return nil
}

func validateInstructions(raw json.RawMessage) error {
	if len(raw) == 0 {
		return badInput("base.instructions is required")
	}
	var obj struct {
		Inline json.RawMessage `json:"inline"`
		Ref    json.RawMessage `json:"ref"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return badInput("base.instructions must be an object with inline text or a prompt ref")
	}
	hasInline := len(obj.Inline) > 0 && string(obj.Inline) != "null"
	hasRef := len(obj.Ref) > 0 && string(obj.Ref) != "null"
	if hasInline && hasRef {
		return badInput("base.instructions must carry either inline or ref, not both")
	}
	if hasInline {
		var s string
		if json.Unmarshal(obj.Inline, &s) != nil {
			return badInput("base.instructions.inline must be a string")
		}
		return nil
	}
	if !hasRef {
		return badInput("base.instructions.ref or inline is required")
	}
	var ref referralPiece
	if err := json.Unmarshal(obj.Ref, &ref); err != nil {
		return badInput("base.instructions.ref must be an object with kind, name, and digest")
	}
	if ref.Kind != kindPrompt {
		return badInput("base.instructions.ref.kind must be %q", kindPrompt)
	}
	if strings.TrimSpace(ref.Name) == "" {
		return badInput("base.instructions.ref.name is required")
	}
	if !validReferralName(ref.Name) {
		return badInput("base.instructions.ref.name %q is invalid: must be 3-63 characters matching [a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?", ref.Name)
	}
	if !digestShape.MatchString(ref.Digest) {
		return pinInvalid("instructions referral must pin a sha256 digest", ref.Kind, ref.Name, ref.Digest)
	}
	return nil
}

func validatePiece(list string, index int, raw json.RawMessage, in *parsedInput) error {
	if len(in.Pieces) >= MaxReferrals {
		return badInput("referral count exceeds maximum of %d across tools, skills, prompts, and subAgents", MaxReferrals)
	}
	var p referralPiece
	if err := json.Unmarshal(raw, &p); err != nil {
		return badInput("%s[%d] is malformed", list, index)
	}
	if !pieceKinds[p.Kind] {
		return badInput("%s[%d].kind %q is not a referral kind", list, index, p.Kind)
	}
	if !listKinds[list][p.Kind] {
		return badInput("kind %q may not ride the %s list", p.Kind, list)
	}
	if strings.TrimSpace(p.Name) == "" {
		return badInput("%s[%d].name is required", list, index)
	}
	if p.Kind == kindTool {
		if containsControlChar(p.Name) {
			return badInput("%s[%d].name contains a control character", list, index)
		}
	} else if !validReferralName(p.Name) {
		return badInput("%s[%d].name %q is invalid: must be 3-63 characters matching [a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?", list, index, p.Name)
	}
	if !policyStates[p.PolicyState] {
		return badInput("%s[%d].policy_state must be clear or pending", list, index)
	}
	if p.ResolvedAt == "" {
		return badInput("%s[%d].resolved_at is required", list, index)
	}
	if _, err := time.Parse(time.RFC3339, p.ResolvedAt); err != nil {
		return badInput("%s[%d].resolved_at must be RFC 3339", list, index)
	}
	switch {
	case p.Digest == digestExternal:
		if p.Kind != kindTool {
			return pinInvalid("the sha256:external sentinel is reserved for tool referrals", p.Kind, p.Name, p.Digest)
		}
		if p.SourceReferral == nil || strings.TrimSpace(*p.SourceReferral) == "" {
			return pinInvalid("an external tool referral requires a provenance source_referral", p.Kind, p.Name, p.Digest)
		}
	case !digestShape.MatchString(p.Digest):
		return pinInvalid("referral must pin a sha256:[a-f0-9]{64} digest; floating version tags are rejected", p.Kind, p.Name, p.Digest)
	}
	in.Pieces = append(in.Pieces, raw)
	in.PolicyStates = append(in.PolicyStates, p.PolicyState)
	return nil
}

// validateValues enforces the reference-only convention: every value is
// a string carrying the plain: literal or secretKeyRef: reference
// prefix. The server never resolves a reference and secret material
// never enters the draft body.
func validateValues(raw json.RawMessage) error {
	if len(raw) == 0 {
		return nil
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal(raw, &values); err != nil {
		return badInput("values must be an object")
	}
	for k, v := range values {
		var s string
		if json.Unmarshal(v, &s) != nil ||
			(!strings.HasPrefix(s, "plain:") && !strings.HasPrefix(s, "secretKeyRef:")) {
			return badInput("values.%s must be a plain: literal or a secretKeyRef: reference", k)
		}
	}
	return nil
}

func validateEvalSetRefs(raw json.RawMessage) error {
	if len(raw) == 0 {
		return nil
	}
	var refs []struct {
		ID      string `json:"id"`
		Version *int   `json:"version"`
	}
	if err := json.Unmarshal(raw, &refs); err != nil {
		return badInput("eval_set_refs must be an array of {id, version}")
	}
	for i, r := range refs {
		if strings.TrimSpace(r.ID) == "" || r.Version == nil || *r.Version < 1 {
			return badInput("eval_set_refs[%d] must carry a non-empty id and a version of at least 1", i)
		}
	}
	return nil
}

// buildRevisionBody assembles the canonical revision body the hash is
// taken over: schemaVersion, name, base, values, pieces.
func buildRevisionBody(in *parsedInput) ([]byte, error) {
	base, err := decodeCanonical(in.Base)
	if err != nil {
		return nil, badInput("base is not valid JSON")
	}
	values := any(map[string]any{})
	if len(in.Values) > 0 {
		if values, err = decodeCanonical(in.Values); err != nil {
			return nil, badInput("values is not valid JSON")
		}
	}
	pieces := make([]any, 0, len(in.Pieces))
	for _, raw := range in.Pieces {
		p, err := decodeCanonical(raw)
		if err != nil {
			return nil, badInput("referral piece is not valid JSON")
		}
		pieces = append(pieces, p)
	}
	return canonicalJSON(map[string]any{
		"schemaVersion": json.Number("1"),
		"name":          in.Name,
		"base":          base,
		"values":        values,
		"pieces":        pieces,
	})
}

// storedRevisionBody mirrors the canonical body persisted on a revision.
type storedRevisionBody struct {
	SchemaVersion int             `json:"schemaVersion"`
	Name          string          `json:"name"`
	Base          json.RawMessage `json:"base"`
	Values        json.RawMessage `json:"values"`
	Pieces        json.RawMessage `json:"pieces"`
}

// piecesOfBody extracts the referral pieces of a stored revision body
// for publish-time re-validation.
func piecesOfBody(body []byte) ([]referralPiece, error) {
	var sb storedRevisionBody
	if err := json.Unmarshal(body, &sb); err != nil {
		return nil, err
	}
	var entries []json.RawMessage
	if len(sb.Pieces) > 0 {
		if err := json.Unmarshal(sb.Pieces, &entries); err != nil {
			return nil, err
		}
	}
	out := make([]referralPiece, 0, len(entries))
	for _, e := range entries {
		var p referralPiece
		if err := json.Unmarshal(e, &p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}
