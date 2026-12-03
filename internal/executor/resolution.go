// §4.4 candidate resolution: the stored revision body is the studio
// envelope (schemaVersion, name, base, values, pieces — the revision
// hash covers it exactly); the SandboxRun CR carries the CONCRETE flat
// AgentDefinitionSpec, digest over its canonical form. Values and
// pieces never ride the CR (D10); referral lists ride as pinned
// references, untouched; a referral the registry cannot serve, a
// manifest/base model-profile conflict, or a missing concrete model
// fails the resolution closed.
package executor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/weftplane/weftplane-studio/internal/composition"
)

// revisionEnvelope mirrors the stored revision body (composition's
// buildRevisionBody output shape).
type revisionEnvelope struct {
	SchemaVersion json.Number     `json:"schemaVersion"`
	Name          string          `json:"name"`
	Base          json.RawMessage `json:"base"`
	Values        json.RawMessage `json:"values"`
	Pieces        json.RawMessage `json:"pieces"`
}

// revisionBase is the base half: an AgentDefinition draft whose
// modelProfile is either a prompt referral ({ref}) or an inline
// concrete profile, and whose instructions carry inline text or a
// prompt referral.
type revisionBase struct {
	ModelProfile json.RawMessage `json:"modelProfile"`
	Instructions json.RawMessage `json:"instructions"`
	Tools        json.RawMessage `json:"tools"`
	Skills       json.RawMessage `json:"skills"`
	Prompts      json.RawMessage `json:"prompts"`
	SubAgents    json.RawMessage `json:"subAgents"`
}

// referralPin is the referral piece subset resolution consumes.
type referralPin struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Digest string `json:"digest"`
}

// manifestModelProfile is the run manifest's §4.4 modelProfile subset
// resolution consults.
type manifestModelProfile struct {
	Name         string
	Provider     string
	Model        string
	HasOverrides bool
}

// resolvedModelProfile is the flat spec's concrete profile. The
// operator's sandbox materializer admits provider Gateway only (D10:
// keys stay in the Gateway) — that gate is the operator's; resolution
// enforces concreteness and the descriptor's hint constraints.
type resolvedModelProfile struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

type resolvedInstructions struct {
	Inline *string `json:"inline"`
}

// resolvedDefinition is the flat spec shape the operator parses
// (v1alpha1 AgentDefinitionSpec); referral lists ride verbatim as
// pinned references.
type resolvedDefinition struct {
	Description  string               `json:"description,omitempty"`
	ModelProfile resolvedModelProfile `json:"modelProfile"`
	Instructions resolvedInstructions `json:"instructions"`
	Tools        json.RawMessage      `json:"tools,omitempty"`
	Skills       json.RawMessage      `json:"skills,omitempty"`
	Prompts      json.RawMessage      `json:"prompts,omitempty"`
	SubAgents    json.RawMessage      `json:"subAgents,omitempty"`
}

// unresolvable wraps a resolution refusal with the refusing piece's
// identity so the run failure names what could not be resolved.
func unresolvable(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrDefinitionUnresolvable, fmt.Sprintf(format, args...))
}

// resolveCandidate turns a §4.4 candidate body into the canonical flat
// spec bytes and their content digest. A body already in the flat
// shape (no envelope base) passes through canonicalization; an
// envelope is resolved concretely.
func resolveCandidate(ctx context.Context, registry PromptArtifacts, workspaceID string, manifest manifestModelProfile, body []byte) ([]byte, string, error) {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(body, &probe); err != nil {
		return nil, "", unresolvable("candidate body is not valid JSON: %v", err)
	}
	if _, isEnvelope := probe["base"]; !isEnvelope {
		return canonicalDefinition(body)
	}
	flat, err := resolveEnvelope(ctx, registry, workspaceID, manifest, body)
	if err != nil {
		return nil, "", err
	}
	return canonicalDefinition(flat)
}

// canonicalDefinition renders the canonical bytes the digest is taken
// over — byte-parity with the operator's re-hash (composition canon).
func canonicalDefinition(flat []byte) ([]byte, string, error) {
	canonical, err := composition.CanonicalJSON(flat)
	if err != nil {
		return nil, "", unresolvable("resolved definition is not canonicalizable: %v", err)
	}
	sum := sha256.Sum256(canonical)
	return canonical, "sha256:" + hex.EncodeToString(sum[:]), nil
}

// resolveEnvelope resolves the studio envelope to the concrete flat
// spec (ruling (a) + B2): the model-profile referral fetches the
// prompt artifact (identity + model hints), the manifest overrides
// supply the concrete {provider, model}, instructions must land
// inline, and the referral lists ride verbatim.
func resolveEnvelope(ctx context.Context, registry PromptArtifacts, workspaceID string, manifest manifestModelProfile, body []byte) ([]byte, error) {
	var env revisionEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, unresolvable("revision body is not a valid envelope: %v", err)
	}
	if len(env.Base) == 0 {
		return nil, unresolvable("revision body carries no base")
	}
	var base revisionBase
	if err := json.Unmarshal(env.Base, &base); err != nil {
		return nil, unresolvable("base is not an object: %v", err)
	}

	flat := resolvedDefinition{Instructions: resolvedInstructions{}}

	// Model profile: the referral path or the inline path — never both.
	var mp struct {
		Ref    *referralPin    `json:"ref"`
		Inline json.RawMessage `json:"inline"`
	}
	if len(base.ModelProfile) == 0 {
		return nil, unresolvable("base.modelProfile is required")
	}
	if err := json.Unmarshal(base.ModelProfile, &mp); err != nil {
		return nil, unresolvable("base.modelProfile is not an object")
	}
	switch {
	case mp.Ref != nil:
		if manifest.Name == "" {
			return nil, unresolvable("manifest modelProfile.name is required to resolve a model-profile referral")
		}
		if manifest.Name != mp.Ref.Name {
			return nil, unresolvable("manifest modelProfile.name %q does not match the pinned referral %q", manifest.Name, mp.Ref.Name)
		}
		// A pin without a digest cannot be verified downstream: the
		// resolve proxy accepts an empty digest and the detail's
		// latest-version check has nothing to compare against — the
		// artifact would silently resolve to whatever the registry
		// serves. Refuse here, at the pin.
		if mp.Ref.Digest == "" {
			return nil, unresolvable("model-profile referral pin %q carries no digest", mp.Ref.Name)
		}
		if !manifest.HasOverrides || manifest.Provider == "" || manifest.Model == "" {
			return nil, unresolvable("manifest modelProfile.overrides must carry a non-empty provider and model")
		}
		if registry == nil {
			return nil, fmt.Errorf("%w: no registry client wired for prompt referral %q", ErrDefinitionUnresolvable, mp.Ref.Name)
		}
		art, err := registry.FetchPromptArtifact(ctx, workspaceID, mp.Ref.Name, mp.Ref.Digest)
		if err != nil {
			return nil, err
		}
		if art.ModelHints != nil && len(art.ModelHints.Providers) > 0 && !containsString(art.ModelHints.Providers, manifest.Provider) {
			return nil, unresolvable("override provider %q is not among the artifact's model hints %v", manifest.Provider, art.ModelHints.Providers)
		}
		flat.ModelProfile = resolvedModelProfile{Provider: manifest.Provider, Model: manifest.Model}
		flat.Description = art.Description
	case len(mp.Inline) > 0 && string(mp.Inline) != "null":
		var inline resolvedModelProfile
		if err := json.Unmarshal(mp.Inline, &inline); err != nil {
			return nil, unresolvable("base.modelProfile.inline is not a concrete profile: %v", err)
		}
		if inline.Provider == "" || inline.Model == "" {
			return nil, unresolvable("base.modelProfile.inline must carry a non-empty provider and model")
		}
		if manifest.HasOverrides {
			return nil, unresolvable("manifest modelProfile.overrides conflict with an inline base model profile")
		}
		flat.ModelProfile = inline
	default:
		return nil, unresolvable("base.modelProfile carries neither a ref nor an inline profile")
	}

	// Instructions: inline text; a prompt referral resolves to the
	// artifact's single template body (the sandbox materializer admits
	// inline instructions only — the CR is self-contained).
	var instr struct {
		Inline *string      `json:"inline"`
		Ref    *referralPin `json:"ref"`
	}
	if len(base.Instructions) == 0 {
		return nil, unresolvable("base.instructions is required")
	}
	if err := json.Unmarshal(base.Instructions, &instr); err != nil {
		return nil, unresolvable("base.instructions is not an object")
	}
	switch {
	case instr.Inline != nil:
		flat.Instructions.Inline = instr.Inline
	case instr.Ref != nil:
		if instr.Ref.Digest == "" {
			return nil, unresolvable("instructions referral pin %q carries no digest", instr.Ref.Name)
		}
		if registry == nil {
			return nil, fmt.Errorf("%w: no registry client wired for instructions referral %q", ErrDefinitionUnresolvable, instr.Ref.Name)
		}
		art, err := registry.FetchPromptArtifact(ctx, workspaceID, instr.Ref.Name, instr.Ref.Digest)
		if err != nil {
			return nil, err
		}
		if len(art.Templates) != 1 {
			return nil, unresolvable("instructions prompt %q carries %d templates; exactly one is resolvable", instr.Ref.Name, len(art.Templates))
		}
		inlined := art.Templates[0].Body
		flat.Instructions.Inline = &inlined
	default:
		return nil, unresolvable("base.instructions carries neither inline nor a prompt ref")
	}

	// Referral lists ride as pinned references (§4.1) — verbatim, never
	// dereferenced. The operator's self-containment gate owns any
	// refusal for shapes the sandbox namespace cannot carry.
	flat.Tools = base.Tools
	flat.Skills = base.Skills
	flat.Prompts = base.Prompts
	flat.SubAgents = base.SubAgents

	return json.Marshal(flat)
}

// parseManifestModelProfile extracts the §4.4 modelProfile the
// resolution consults; a manifest without one is the zero value.
func parseManifestModelProfile(raw json.RawMessage) (manifestModelProfile, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return manifestModelProfile{}, nil
	}
	var root struct {
		Name      string          `json:"name"`
		Overrides json.RawMessage `json:"overrides"`
	}
	if err := json.Unmarshal(raw, &root); err != nil {
		return manifestModelProfile{}, unresolvable("manifest modelProfile is not an object")
	}
	out := manifestModelProfile{Name: root.Name}
	if len(root.Overrides) > 0 && string(root.Overrides) != "null" {
		var ov struct {
			Provider string `json:"provider"`
			Model    string `json:"model"`
		}
		if err := json.Unmarshal(root.Overrides, &ov); err != nil {
			return manifestModelProfile{}, unresolvable("manifest modelProfile.overrides is not an object")
		}
		out.Provider, out.Model = ov.Provider, ov.Model
		out.HasOverrides = true
	}
	return out, nil
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
