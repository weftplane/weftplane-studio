// Inline artifact assembly for Core-mediated publishing: the stored revision
// envelope is compiled into the C3 agent descriptor plus the instructions
// layer Core stages in Registry. Studio never writes Registry directly.
package composition

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const instructionsMediaType = "application/vnd.weftplane.agent.instructions.v1+markdown"

const semverPattern = `^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`

var semverShape = regexp.MustCompile(semverPattern)

var artifactNameShape = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// Registry C3 hard limits mirrored for local pre-validation.
const (
	MaxReferrals         = 100
	MaxDescriptorBytes   = 1 << 20
	MaxInstructionsBytes = 256 << 10
)

var (
	ErrPublishUnavailable = errors.New("composition: publish handoff unavailable")
	ErrPromptUnresolvable = errors.New("composition: prompt artifact unresolvable")
)

type PublishLayer struct {
	MediaType     string `json:"mediaType"`
	ContentBase64 string `json:"contentBase64"`
}

type PublishArtifact struct {
	Name       string          `json:"name"`
	Version    string          `json:"version"`
	Descriptor json.RawMessage `json:"descriptor"`
	Layers     []PublishLayer  `json:"layers"`
}

type PromptMaterial struct {
	Templates   []struct{ Body string }
	Description string
	ModelHints  *struct{ Providers []string }
}

type PromptResolver interface {
	FetchPromptMaterial(ctx context.Context, workspaceID, name, digest string) (PromptMaterial, error)
}

type agentDescriptor struct {
	SchemaVersion int                 `json:"schemaVersion"`
	Type          string              `json:"type"`
	Spec          agentDescriptorSpec `json:"spec"`
}

type agentDescriptorSpec struct {
	Name               string              `json:"name"`
	Version            string              `json:"version"`
	Description        string              `json:"description,omitempty"`
	Model              *modelRequirements  `json:"model,omitempty"`
	References         *artifactReferences `json:"references,omitempty"`
	InstructionsDigest string              `json:"instructionsDigest"`
	Annotations        map[string]string   `json:"annotations"`
}

type modelRequirements struct {
	Providers []string `json:"providers,omitempty"`
}

type artifactReferences struct {
	Tools     []artifactReferral `json:"tools,omitempty"`
	MCP       []artifactReferral `json:"mcp,omitempty"`
	Skills    []artifactReferral `json:"skills,omitempty"`
	Prompts   []artifactReferral `json:"prompts,omitempty"`
	SubAgents []artifactReferral `json:"subAgents,omitempty"`
}

type artifactReferral struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Digest string `json:"digest,omitempty"`
}

type promptPinRef struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Digest string `json:"digest"`
}

type modelProfileInput struct {
	Ref    *promptPinRef   `json:"ref"`
	Inline json.RawMessage `json:"inline"`
}

type instructionsInput struct {
	Inline *string       `json:"inline"`
	Ref    *promptPinRef `json:"ref"`
}

func validSemver(v string) bool {
	if !semverShape.MatchString(v) {
		return false
	}
	withoutBuild := v
	if i := strings.IndexByte(withoutBuild, '+'); i >= 0 {
		withoutBuild = withoutBuild[:i]
	}
	if i := strings.IndexByte(withoutBuild, '-'); i >= 0 {
		for _, id := range strings.Split(withoutBuild[i+1:], ".") {
			if semverNumericIdentifier(id) && len(id) > 1 && id[0] == '0' {
				return false
			}
		}
	}
	return true
}

func semverNumericIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func validArtifactName(name string) bool {
	return len(name) >= 3 && len(name) <= 63 && artifactNameShape.MatchString(name)
}

func validReferralName(name string) bool {
	return validArtifactName(name)
}

func containsControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func validateArtifactNameError(name string) error {
	if validArtifactName(name) {
		return nil
	}
	return &PublishDeniedError{Detail: fmt.Sprintf("artifact name %q is invalid: must be 3-63 characters matching [a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?", name)}
}

func invalidVersionError() error {
	return &inputError{
		Status: 422,
		Type:   "invalid-input",
		Detail: "version must be Semantic Versioning 2.0.0 without a leading v",
	}
}

func revisionArtifactName(body []byte) (string, error) {
	var rev storedRevisionBody
	if err := json.Unmarshal(body, &rev); err != nil {
		return "", &PublishDeniedError{Detail: "stored revision body is malformed"}
	}
	return rev.Name, nil
}

// BuildPublishArtifact compiles a stored revision envelope into the inline
// C3 agent artifact posted to Core's publish orchestrator.
func BuildPublishArtifact(ctx context.Context, resolver PromptResolver, workspaceID, draftID string, revision int, revisionHash string, body []byte, version string) (PublishArtifact, error) {
	return buildPublishArtifact(ctx, resolver, workspaceID, draftID, revision, revisionHash, body, version)
}

func buildPublishArtifact(ctx context.Context, resolver PromptResolver, workspaceID, draftID string, revision int, revisionHash string, body []byte, version string) (PublishArtifact, error) {
	var rev storedRevisionBody
	if err := json.Unmarshal(body, &rev); err != nil {
		return PublishArtifact{}, &PublishDeniedError{Detail: "stored revision body is malformed"}
	}
	if rev.SchemaVersion != 1 {
		return PublishArtifact{}, &PublishDeniedError{Detail: fmt.Sprintf("stored revision schemaVersion %d is not supported", rev.SchemaVersion)}
	}
	if err := validateArtifactNameError(rev.Name); err != nil {
		return PublishArtifact{}, err
	}
	if !validSemver(version) {
		return PublishArtifact{}, invalidVersionError()
	}
	if len(rev.Base) == 0 || string(rev.Base) == "null" {
		return PublishArtifact{}, &PublishDeniedError{Detail: "stored revision carries no base"}
	}
	var base baseEnvelope
	if err := json.Unmarshal(rev.Base, &base); err != nil {
		return PublishArtifact{}, &PublishDeniedError{Detail: "stored revision base is malformed"}
	}

	spec := agentDescriptorSpec{
		Name:    rev.Name,
		Version: version,
		Annotations: map[string]string{
			"studio.workspace":     workspaceID,
			"studio.draft":         draftID,
			"studio.revision":      strconv.Itoa(revision),
			"studio.revision-hash": revisionHash,
		},
	}

	description, providers, err := resolveModelProfile(ctx, resolver, workspaceID, base.ModelProfile)
	if err != nil {
		return PublishArtifact{}, err
	}
	spec.Description = description
	if len(providers) > 0 {
		spec.Model = &modelRequirements{Providers: providers}
	}

	instructionsText, err := resolveInstructions(ctx, resolver, workspaceID, base.Instructions)
	if err != nil {
		return PublishArtifact{}, err
	}
	instructionsBytes := []byte(instructionsText)
	if len(instructionsBytes) > MaxInstructionsBytes {
		return PublishArtifact{}, &PublishDeniedError{Detail: fmt.Sprintf("instructions %d bytes exceeds maximum %d bytes", len(instructionsBytes), MaxInstructionsBytes)}
	}
	sum := sha256.Sum256(instructionsBytes)
	spec.InstructionsDigest = "sha256:" + hex.EncodeToString(sum[:])

	refs, err := buildArtifactReferences(base)
	if err != nil {
		return PublishArtifact{}, err
	}
	spec.References = refs

	descriptor, err := json.Marshal(agentDescriptor{SchemaVersion: 1, Type: "agent", Spec: spec})
	if err != nil {
		return PublishArtifact{}, err
	}
	if len(descriptor) > MaxDescriptorBytes {
		return PublishArtifact{}, &PublishDeniedError{Detail: fmt.Sprintf("agent descriptor %d bytes exceeds maximum %d bytes", len(descriptor), MaxDescriptorBytes)}
	}
	return PublishArtifact{
		Name:       rev.Name,
		Version:    version,
		Descriptor: descriptor,
		Layers: []PublishLayer{{
			MediaType:     instructionsMediaType,
			ContentBase64: base64.StdEncoding.EncodeToString(instructionsBytes),
		}},
	}, nil
}

func resolveModelProfile(ctx context.Context, resolver PromptResolver, workspaceID string, raw json.RawMessage) (string, []string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil, &PublishDeniedError{Detail: "base.modelProfile is required"}
	}
	var mp modelProfileInput
	if err := json.Unmarshal(raw, &mp); err != nil {
		return "", nil, &PublishDeniedError{Detail: "base.modelProfile must be an object"}
	}
	if mp.Ref != nil {
		mat, err := resolvePromptRef(ctx, resolver, workspaceID, "modelProfile", mp.Ref)
		if err != nil {
			return "", nil, err
		}
		var providers []string
		if mat.ModelHints != nil && len(mat.ModelHints.Providers) > 0 {
			providers = append([]string(nil), mat.ModelHints.Providers...)
		}
		return mat.Description, providers, nil
	}
	if len(mp.Inline) > 0 && string(mp.Inline) != "null" {
		var inline struct {
			Provider string `json:"provider"`
			Model    string `json:"model"`
		}
		if err := json.Unmarshal(mp.Inline, &inline); err != nil {
			return "", nil, &PublishDeniedError{Detail: "base.modelProfile.inline is not a concrete profile"}
		}
		if strings.TrimSpace(inline.Provider) == "" || strings.TrimSpace(inline.Model) == "" {
			return "", nil, &PublishDeniedError{Detail: "base.modelProfile.inline requires non-empty provider and model"}
		}
		return "", []string{inline.Provider}, nil
	}
	return "", nil, &PublishDeniedError{Detail: "base.modelProfile carries neither a ref nor an inline profile"}
}

func resolveInstructions(ctx context.Context, resolver PromptResolver, workspaceID string, raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", &PublishDeniedError{Detail: "base.instructions is required"}
	}
	var instr instructionsInput
	if err := json.Unmarshal(raw, &instr); err != nil {
		return "", &PublishDeniedError{Detail: "base.instructions must be an object"}
	}
	if instr.Inline != nil && instr.Ref != nil {
		return "", &PublishDeniedError{Detail: "base.instructions must carry either inline or ref, not both"}
	}
	if instr.Inline != nil {
		return *instr.Inline, nil
	}
	if instr.Ref != nil {
		mat, err := resolvePromptRef(ctx, resolver, workspaceID, "instructions", instr.Ref)
		if err != nil {
			return "", err
		}
		if len(mat.Templates) != 1 {
			return "", &PublishDeniedError{Detail: fmt.Sprintf("instructions prompt %q carries %d templates; exactly one is required", instr.Ref.Name, len(mat.Templates))}
		}
		return mat.Templates[0].Body, nil
	}
	return "", &PublishDeniedError{Detail: "base.instructions carries neither inline text nor a prompt ref"}
}

func resolvePromptRef(ctx context.Context, resolver PromptResolver, workspaceID, field string, ref *promptPinRef) (PromptMaterial, error) {
	if ref.Kind != kindPrompt {
		return PromptMaterial{}, &PublishDeniedError{Detail: fmt.Sprintf("%s referral %q must be of kind %q", field, ref.Name, kindPrompt)}
	}
	if !validReferralName(ref.Name) {
		return PromptMaterial{}, &PublishDeniedError{Detail: fmt.Sprintf("%s prompt referral name %q is invalid: must be 3-63 characters matching [a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?", field, ref.Name)}
	}
	if ref.Digest == digestExternal || !digestShape.MatchString(ref.Digest) {
		return PromptMaterial{}, &PublishDeniedError{Detail: fmt.Sprintf("%s prompt referral %q must pin a sha256:[a-f0-9]{64} digest", field, ref.Name)}
	}
	if resolver == nil {
		return PromptMaterial{}, fmt.Errorf("%w: no prompt resolver wired for %s referral %q", ErrPublishUnavailable, field, ref.Name)
	}
	mat, err := resolver.FetchPromptMaterial(ctx, workspaceID, ref.Name, ref.Digest)
	if err != nil {
		if errors.Is(err, ErrPublishUnavailable) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return PromptMaterial{}, fmt.Errorf("%w: resolve %s prompt %q: %v", ErrPublishUnavailable, field, ref.Name, err)
		}
		return PromptMaterial{}, &PublishDeniedError{Detail: fmt.Sprintf("%s prompt %q (%s) is unresolvable: %v", field, ref.Name, ref.Digest, err)}
	}
	return mat, nil
}

func buildArtifactReferences(base baseEnvelope) (*artifactReferences, error) {
	total := len(base.Tools) + len(base.Skills) + len(base.Prompts) + len(base.SubAgents)
	if total > MaxReferrals {
		return nil, &PublishDeniedError{Detail: fmt.Sprintf("referral count %d exceeds maximum %d across tools, skills, prompts, and subAgents", total, MaxReferrals)}
	}
	refs := &artifactReferences{}
	for i, raw := range base.Tools {
		r, err := decodeArtifactReferral("tools", i, raw)
		if err != nil {
			return nil, err
		}
		switch r.Kind {
		case kindTool:
			refs.Tools = append(refs.Tools, artifactReferral{Kind: kindTool, Name: r.Name})
		case kindMCP:
			d, err := referralDigest("tools", i, r)
			if err != nil {
				return nil, err
			}
			refs.MCP = append(refs.MCP, artifactReferral{Kind: kindMCP, Name: r.Name, Digest: d})
		default:
			return nil, &PublishDeniedError{Detail: fmt.Sprintf("base.tools[%d] has kind %q; tools list admits only tool or mcp", i, r.Kind)}
		}
	}
	lists := []struct {
		name   string
		kind   string
		raw    []json.RawMessage
		target *[]artifactReferral
	}{
		{"skills", kindSkill, base.Skills, &refs.Skills},
		{"prompts", kindPrompt, base.Prompts, &refs.Prompts},
		{"subAgents", kindSubAgent, base.SubAgents, &refs.SubAgents},
	}
	for _, list := range lists {
		for i, raw := range list.raw {
			r, err := decodeArtifactReferral(list.name, i, raw)
			if err != nil {
				return nil, err
			}
			if r.Kind != list.kind {
				return nil, &PublishDeniedError{Detail: fmt.Sprintf("base.%s[%d] has kind %q; expected %q", list.name, i, r.Kind, list.kind)}
			}
			d, err := referralDigest(list.name, i, r)
			if err != nil {
				return nil, err
			}
			*list.target = append(*list.target, artifactReferral{Kind: r.Kind, Name: r.Name, Digest: d})
		}
	}
	if len(refs.Tools) == 0 && len(refs.MCP) == 0 && len(refs.Skills) == 0 && len(refs.Prompts) == 0 && len(refs.SubAgents) == 0 {
		return nil, nil
	}
	return refs, nil
}

func decodeArtifactReferral(list string, index int, raw json.RawMessage) (artifactReferral, error) {
	var r artifactReferral
	if err := json.Unmarshal(raw, &r); err != nil {
		return artifactReferral{}, &PublishDeniedError{Detail: fmt.Sprintf("base.%s[%d] is malformed", list, index)}
	}
	if strings.TrimSpace(r.Name) == "" {
		return artifactReferral{}, &PublishDeniedError{Detail: fmt.Sprintf("base.%s[%d].name is required", list, index)}
	}
	if r.Kind == kindTool && containsControlChar(r.Name) {
		return artifactReferral{}, &PublishDeniedError{Detail: fmt.Sprintf("base.%s[%d].name %q contains a control character", list, index, r.Name)}
	}
	return r, nil
}

func referralDigest(list string, index int, r artifactReferral) (string, error) {
	if !validReferralName(r.Name) {
		return "", &PublishDeniedError{Detail: fmt.Sprintf("base.%s[%d] referral name %q is invalid: must be 3-63 characters matching [a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?", list, index, r.Name)}
	}
	if r.Digest == digestExternal || !digestShape.MatchString(r.Digest) {
		return "", &PublishDeniedError{Detail: fmt.Sprintf("base.%s[%d] referral %q must pin a sha256:[a-f0-9]{64} digest", list, index, r.Name)}
	}
	return r.Digest, nil
}
