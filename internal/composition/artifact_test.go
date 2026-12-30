package composition

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/weftplane/weftplane-studio/internal/authz"
)

const (
	mcpPin    = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	skillPin  = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	promptPin = "sha256:3333333333333333333333333333333333333333333333333333333333333333"
	agentPin  = "sha256:4444444444444444444444444444444444444444444444444444444444444444"
)

func storedRevision(name, base string) []byte {
	return []byte(`{"schemaVersion":1,"name":"` + name + `","base":` + base + `,"values":{},"pieces":[]}`)
}

func inlineBase(extra string) string {
	return `{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"inline":"x"}` + extra + `}`
}

func decodeMap(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("decode object: %v (%s)", err, raw)
	}
	return m
}

func expectDenied(t *testing.T, err error, substrs ...string) {
	t.Helper()
	var denied *PublishDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("want PublishDeniedError, got %v", err)
	}
	for _, s := range substrs {
		if !strings.Contains(denied.Detail, s) {
			t.Fatalf("denial detail %q missing %q", denied.Detail, s)
		}
	}
}

func TestBuildPublishArtifactDescriptorAndLayers(t *testing.T) {
	base := `{
		"modelProfile":{"ref":{"kind":"prompt","name":"profile-prompt","digest":"` + validPin + `"}},
		"instructions":{"inline":"line one\nline two"},
		"tools":[
			{"kind":"tool","name":"shell","digest":"sha256:external","resolved_at":"2026-11-17T10:12:00Z","policy_state":"clear","source_referral":"oci://registry.example/shell"},
			{"kind":"mcp","name":"github","digest":"` + mcpPin + `","resolved_at":"2026-11-17T10:12:00Z","policy_state":"clear"},
			{"kind":"tool","name":"second","digest":"` + validPin + `","resolved_at":"2026-11-17T10:12:00Z","policy_state":"clear"}
		],
		"skills":[{"kind":"skill","name":"skill-one","digest":"` + skillPin + `","resolved_at":"2026-11-17T10:12:00Z","policy_state":"clear"}],
		"prompts":[{"kind":"prompt","name":"prompt-one","digest":"` + promptPin + `","resolved_at":"2026-11-17T10:12:00Z","policy_state":"clear"}],
		"subAgents":[{"kind":"subAgent","name":"agent-one","digest":"` + agentPin + `","resolved_at":"2026-11-17T10:12:00Z","policy_state":"clear"}]
	}`
	hash := "sha256:" + strings.Repeat("9a", 32)
	resolver := &fakePromptResolver{material: PromptMaterial{
		Description: "Triage profile",
		Templates:   []struct{ Body string }{{Body: "unused profile template"}},
		ModelHints:  &struct{ Providers []string }{Providers: []string{"Gateway", "openai"}},
	}}
	art, err := BuildPublishArtifact(context.Background(), resolver, "ws-1", "draft-1", 7, hash, storedRevision("sre-triage", base), "1.4.0")
	if err != nil {
		t.Fatalf("BuildPublishArtifact: %v", err)
	}
	if resolver.calls != 1 || resolver.lastWorkspace != "ws-1" || resolver.lastName != "profile-prompt" || resolver.lastDigest != validPin {
		t.Fatalf("resolver call: %+v", resolver)
	}
	if art.Name != "sre-triage" || art.Version != "1.4.0" || len(art.Layers) != 1 {
		t.Fatalf("artifact identity: %+v", art)
	}
	if art.Layers[0].MediaType != instructionsMediaType {
		t.Fatalf("media type: %q", art.Layers[0].MediaType)
	}
	layerBytes, err := base64.StdEncoding.DecodeString(art.Layers[0].ContentBase64)
	if err != nil {
		t.Fatalf("layer base64: %v", err)
	}
	if string(layerBytes) != "line one\nline two" {
		t.Fatalf("layer bytes: %q", layerBytes)
	}
	sum := sha256.Sum256(layerBytes)
	wantDigest := "sha256:" + hex.EncodeToString(sum[:])

	top := decodeMap(t, art.Descriptor)
	if len(top) != 3 || top["schemaVersion"] != float64(1) || top["type"] != "agent" {
		t.Fatalf("descriptor envelope: %s", art.Descriptor)
	}
	spec, ok := top["spec"].(map[string]any)
	if !ok {
		t.Fatalf("spec: %s", art.Descriptor)
	}
	if len(spec) != 7 {
		t.Fatalf("descriptor spec carries unexpected fields: %s", art.Descriptor)
	}
	if spec["name"] != "sre-triage" || spec["version"] != "1.4.0" || spec["description"] != "Triage profile" {
		t.Fatalf("descriptor identity: %s", art.Descriptor)
	}
	if spec["instructionsDigest"] != wantDigest {
		t.Fatalf("instructionsDigest %v want %s", spec["instructionsDigest"], wantDigest)
	}
	for _, forbidden := range []string{"license", "authors", "labels", "io", "evals"} {
		if _, present := spec[forbidden]; present {
			t.Fatalf("descriptor spec must omit %s: %s", forbidden, art.Descriptor)
		}
	}
	model, ok := spec["model"].(map[string]any)
	if !ok {
		t.Fatalf("model: %s", art.Descriptor)
	}
	providers, _ := model["providers"].([]any)
	if len(providers) != 2 || providers[0] != "Gateway" || providers[1] != "openai" {
		t.Fatalf("providers: %v", providers)
	}
	annotations, _ := spec["annotations"].(map[string]any)
	if len(annotations) != 4 || annotations["studio.workspace"] != "ws-1" || annotations["studio.draft"] != "draft-1" ||
		annotations["studio.revision"] != "7" || annotations["studio.revision-hash"] != hash {
		t.Fatalf("annotations: %v", annotations)
	}
	annotationKeyShape := regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
	for key := range annotations {
		if !annotationKeyShape.MatchString(key) {
			t.Fatalf("annotation key %q must match Registry lowercase reverse-DNS grammar", key)
		}
	}
	refs, ok := spec["references"].(map[string]any)
	if !ok {
		t.Fatalf("references: %s", art.Descriptor)
	}
	tools, _ := refs["tools"].([]any)
	if len(tools) != 2 {
		t.Fatalf("tools refs: %v", refs["tools"])
	}
	firstTool, _ := tools[0].(map[string]any)
	secondTool, _ := tools[1].(map[string]any)
	if firstTool["kind"] != "tool" || firstTool["name"] != "shell" || secondTool["name"] != "second" {
		t.Fatalf("tools order/name: %v", tools)
	}
	for i, raw := range tools {
		if _, hasDigest := raw.(map[string]any)["digest"]; hasDigest {
			t.Fatalf("tools[%d] must strip digest: %v", i, raw)
		}
	}
	mcp, _ := refs["mcp"].([]any)
	if len(mcp) != 1 {
		t.Fatalf("mcp refs: %v", refs["mcp"])
	}
	mcpRef, _ := mcp[0].(map[string]any)
	if mcpRef["kind"] != "mcp" || mcpRef["name"] != "github" || mcpRef["digest"] != mcpPin {
		t.Fatalf("mcp ref: %v", mcpRef)
	}
	for bucket, want := range map[string]struct {
		kind, name, digest string
	}{
		"skills":    {kindSkill, "skill-one", skillPin},
		"prompts":   {kindPrompt, "prompt-one", promptPin},
		"subAgents": {kindSubAgent, "agent-one", agentPin},
	} {
		items, _ := refs[bucket].([]any)
		if len(items) != 1 {
			t.Fatalf("%s refs: %v", bucket, refs[bucket])
		}
		item, _ := items[0].(map[string]any)
		if item["kind"] != want.kind || item["name"] != want.name || item["digest"] != want.digest {
			t.Fatalf("%s ref: %v", bucket, item)
		}
	}
}

func TestBuildPublishArtifactInlineProfileAndEmptyInstructions(t *testing.T) {
	base := `{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"inline":""},"tools":[]}`
	art, err := BuildPublishArtifact(context.Background(), nil, "ws-1", "draft-1", 1, "sha256:"+strings.Repeat("ab", 32), storedRevision("sre-triage", base), "0.1.1")
	if err != nil {
		t.Fatalf("BuildPublishArtifact: %v", err)
	}
	top := decodeMap(t, art.Descriptor)
	spec, _ := top["spec"].(map[string]any)
	if _, present := spec["description"]; present {
		t.Fatalf("inline modelProfile must omit description: %s", art.Descriptor)
	}
	model, _ := spec["model"].(map[string]any)
	providers, _ := model["providers"].([]any)
	if len(providers) != 1 || providers[0] != "Gateway" {
		t.Fatalf("inline providers: %v", providers)
	}
	if _, present := spec["references"]; present {
		t.Fatalf("empty referral lists must omit references: %s", art.Descriptor)
	}
	sum := sha256.Sum256(nil)
	if spec["instructionsDigest"] != "sha256:"+hex.EncodeToString(sum[:]) {
		t.Fatalf("empty instructions digest: %s", art.Descriptor)
	}
	layer, err := base64.StdEncoding.DecodeString(art.Layers[0].ContentBase64)
	if err != nil || len(layer) != 0 {
		t.Fatalf("empty instructions layer: %q err %v", layer, err)
	}
}

func TestBuildPublishArtifactRefEmptyDescriptionAndHintsOmitted(t *testing.T) {
	base := `{"modelProfile":{"ref":{"kind":"prompt","name":"profile","digest":"` + validPin + `"}},"instructions":{"inline":"x"}}`
	resolver := &fakePromptResolver{material: PromptMaterial{
		ModelHints: &struct{ Providers []string }{Providers: []string{}},
	}}
	art, err := BuildPublishArtifact(context.Background(), resolver, "ws-1", "draft-1", 2, "sha256:"+strings.Repeat("cd", 32), storedRevision("sre-triage", base), "1.0.0")
	if err != nil {
		t.Fatalf("BuildPublishArtifact: %v", err)
	}
	spec := decodeMap(t, art.Descriptor)["spec"].(map[string]any)
	if _, present := spec["description"]; present {
		t.Fatalf("empty description must be omitted: %s", art.Descriptor)
	}
	if _, present := spec["model"]; present {
		t.Fatalf("empty model hints must omit model: %s", art.Descriptor)
	}
}

func TestBuildPublishArtifactInstructionsRef(t *testing.T) {
	base := `{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"ref":{"kind":"prompt","name":"instr-prompt","digest":"` + promptPin + `"}}}`
	resolver := &fakePromptResolver{material: PromptMaterial{
		Description: "ignored for instructions",
		Templates:   []struct{ Body string }{{Body: "resolved instructions"}},
	}}
	art, err := BuildPublishArtifact(context.Background(), resolver, "ws-1", "draft-1", 3, "sha256:"+strings.Repeat("ef", 32), storedRevision("sre-triage", base), "1.0.0")
	if err != nil {
		t.Fatalf("BuildPublishArtifact: %v", err)
	}
	if resolver.calls != 1 || resolver.lastWorkspace != "ws-1" || resolver.lastName != "instr-prompt" || resolver.lastDigest != promptPin {
		t.Fatalf("resolver call: %+v", resolver)
	}
	layer, err := base64.StdEncoding.DecodeString(art.Layers[0].ContentBase64)
	if err != nil || string(layer) != "resolved instructions" {
		t.Fatalf("instructions layer: %q err %v", layer, err)
	}
	sum := sha256.Sum256([]byte("resolved instructions"))
	spec := decodeMap(t, art.Descriptor)["spec"].(map[string]any)
	if spec["instructionsDigest"] != "sha256:"+hex.EncodeToString(sum[:]) {
		t.Fatalf("instructions digest: %s", art.Descriptor)
	}
}

func TestBuildPublishArtifactInstructionsRefTemplateCount(t *testing.T) {
	base := `{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"ref":{"kind":"prompt","name":"instr-prompt","digest":"` + promptPin + `"}}}`
	for _, count := range []int{0, 2} {
		t.Run(fmt.Sprintf("templates=%d", count), func(t *testing.T) {
			var templates []struct{ Body string }
			for i := 0; i < count; i++ {
				templates = append(templates, struct{ Body string }{Body: "body"})
			}
			resolver := &fakePromptResolver{material: PromptMaterial{Templates: templates}}
			_, err := BuildPublishArtifact(context.Background(), resolver, "ws-1", "draft-1", 1, "sha256:"+strings.Repeat("01", 32), storedRevision("sre-triage", base), "1.0.0")
			expectDenied(t, err, "instr-prompt", "exactly one")
		})
	}
}

func TestBuildPublishArtifactInstructionsInlineAndRefRejected(t *testing.T) {
	base := `{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"inline":"x","ref":{"kind":"prompt","name":"instr-prompt","digest":"` + promptPin + `"}}}`
	resolver := &fakePromptResolver{material: PromptMaterial{Templates: []struct{ Body string }{{Body: "resolved"}}}}
	_, err := BuildPublishArtifact(context.Background(), resolver, "ws-1", "draft-1", 1, "sha256:"+strings.Repeat("34", 32), storedRevision("sre-triage", base), "1.0.0")
	expectDenied(t, err, "not both")
	if resolver.calls != 0 {
		t.Fatalf("resolver called for ambiguous instructions")
	}
}

func TestBuildPublishArtifactInstructionsRefKindRejected(t *testing.T) {
	base := `{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"ref":{"kind":"tool","name":"instr-prompt","digest":"` + promptPin + `"}}}`
	_, err := BuildPublishArtifact(context.Background(), nil, "ws-1", "draft-1", 1, "sha256:"+strings.Repeat("56", 32), storedRevision("sre-triage", base), "1.0.0")
	expectDenied(t, err, "instr-prompt", "kind")
}

func TestBuildPublishArtifactPromptRefFailures(t *testing.T) {
	profileBase := `{"modelProfile":{"ref":{"kind":"prompt","name":"profile-prompt","digest":"` + validPin + `"}},"instructions":{"inline":"x"}}`
	instructionsBase := `{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"ref":{"kind":"prompt","name":"instr-prompt","digest":"` + promptPin + `"}}}`
	rev := storedRevision("sre-triage", profileBase)
	hash := "sha256:" + strings.Repeat("12", 32)

	t.Run("nil resolver is unavailable", func(t *testing.T) {
		_, err := BuildPublishArtifact(context.Background(), nil, "ws-1", "draft-1", 1, hash, rev, "1.0.0")
		if !errors.Is(err, ErrPublishUnavailable) {
			t.Fatalf("nil resolver: %v", err)
		}
	})

	t.Run("transport error is unavailable", func(t *testing.T) {
		resolver := &fakePromptResolver{err: fmt.Errorf("%w: transport down", ErrPublishUnavailable)}
		_, err := BuildPublishArtifact(context.Background(), resolver, "ws-1", "draft-1", 1, hash, rev, "1.0.0")
		if !errors.Is(err, ErrPublishUnavailable) {
			t.Fatalf("transport: %v", err)
		}
	})

	t.Run("unresolvable prompt names piece", func(t *testing.T) {
		resolver := &fakePromptResolver{err: fmt.Errorf("%w: tombstoned", ErrPromptUnresolvable)}
		_, err := BuildPublishArtifact(context.Background(), resolver, "ws-1", "draft-1", 1, hash, rev, "1.0.0")
		expectDenied(t, err, "profile-prompt")
	})

	t.Run("generic fetch failure names piece", func(t *testing.T) {
		resolver := &fakePromptResolver{err: errors.New("not found")}
		_, err := BuildPublishArtifact(context.Background(), resolver, "ws-1", "draft-1", 1, hash, rev, "1.0.0")
		expectDenied(t, err, "profile-prompt")
	})

	t.Run("instructions fetch failure names piece", func(t *testing.T) {
		resolver := &fakePromptResolver{err: errors.New("tombstoned")}
		_, err := BuildPublishArtifact(context.Background(), resolver, "ws-1", "draft-1", 1, hash, storedRevision("sre-triage", instructionsBase), "1.0.0")
		expectDenied(t, err, "instr-prompt")
	})

	t.Run("invalid model profile digest", func(t *testing.T) {
		bad := storedRevision("sre-triage", `{"modelProfile":{"ref":{"kind":"prompt","name":"profile-prompt","digest":"latest"}},"instructions":{"inline":"x"}}`)
		_, err := BuildPublishArtifact(context.Background(), nil, "ws-1", "draft-1", 1, hash, bad, "1.0.0")
		expectDenied(t, err, "profile-prompt", "sha256")
	})

	t.Run("external sentinel on instructions ref", func(t *testing.T) {
		bad := storedRevision("sre-triage", `{"modelProfile":{"inline":{"provider":"Gateway","model":"m"}},"instructions":{"ref":{"kind":"prompt","name":"instr-prompt","digest":"sha256:external"}}}`)
		_, err := BuildPublishArtifact(context.Background(), nil, "ws-1", "draft-1", 1, hash, bad, "1.0.0")
		expectDenied(t, err, "instr-prompt", "sha256")
	})
}

func TestBuildPublishArtifactReferralValidation(t *testing.T) {
	cases := []struct {
		name   string
		extra  string
		substr []string
	}{
		{
			name:   "mcp external sentinel rejected",
			extra:  `,"tools":[{"kind":"mcp","name":"mcp-one","digest":"sha256:external"}]`,
			substr: []string{"base.tools[0]", `"mcp-one"`, "sha256"},
		},
		{
			name:   "skill external sentinel rejected",
			extra:  `,"skills":[{"kind":"skill","name":"skill-one","digest":"sha256:external"}]`,
			substr: []string{"base.skills[0]", `"skill-one"`, "sha256"},
		},
		{
			name:   "prompt invalid digest rejected",
			extra:  `,"prompts":[{"kind":"prompt","name":"prompt-one","digest":"latest"}]`,
			substr: []string{"base.prompts[0]", `"prompt-one"`, "sha256"},
		},
		{
			name:   "subagent missing digest rejected",
			extra:  `,"subAgents":[{"kind":"subAgent","name":"agent-one"}]`,
			substr: []string{"base.subAgents[0]", `"agent-one"`, "sha256"},
		},
		{
			name:   "kind mismatch in skills rejected",
			extra:  `,"skills":[{"kind":"tool","name":"s","digest":"` + skillPin + `"}]`,
			substr: []string{"base.skills[0]", "skill"},
		},
		{
			name:   "kind mismatch in tools rejected",
			extra:  `,"tools":[{"kind":"skill","name":"s","digest":"` + skillPin + `"}]`,
			substr: []string{"base.tools[0]", "tool", "mcp"},
		},
		{
			name:   "referent name required",
			extra:  `,"tools":[{"kind":"tool","name":""}]`,
			substr: []string{"base.tools[0]", "name"},
		},
	}
	hash := "sha256:" + strings.Repeat("34", 32)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := BuildPublishArtifact(context.Background(), nil, "ws-1", "draft-1", 1, hash, storedRevision("sre-triage", inlineBase(tc.extra)), "1.0.0")
			expectDenied(t, err, tc.substr...)
		})
	}
}

func TestBuildPublishArtifactSatisfiesRegistryConstraints(t *testing.T) {
	base := `{
		"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},
		"instructions":{"inline":"follow policy"},
		"tools":[
			{"kind":"tool","name":"shell"},
			{"kind":"mcp","name":"github","digest":"` + mcpPin + `"}
		],
		"skills":[{"kind":"skill","name":"skill-one","digest":"` + skillPin + `"}],
		"prompts":[{"kind":"prompt","name":"prompt-one","digest":"` + promptPin + `"}],
		"subAgents":[{"kind":"subAgent","name":"agent-one","digest":"` + agentPin + `"}]
	}`
	art, err := BuildPublishArtifact(context.Background(), nil, "ws-1", "draft-1", 1, "sha256:"+strings.Repeat("78", 32), storedRevision("sre-triage", base), "1.0.0")
	if err != nil {
		t.Fatalf("BuildPublishArtifact: %v", err)
	}
	if len(art.Descriptor) > MaxDescriptorBytes {
		t.Fatalf("descriptor %d bytes exceeds %d", len(art.Descriptor), MaxDescriptorBytes)
	}
	if len(art.Layers) != 1 {
		t.Fatalf("layers: %+v", art.Layers)
	}
	layer, err := base64.StdEncoding.DecodeString(art.Layers[0].ContentBase64)
	if err != nil || len(layer) > MaxInstructionsBytes {
		t.Fatalf("instructions layer %d bytes, err %v", len(layer), err)
	}
	top := decodeMap(t, art.Descriptor)
	spec, _ := top["spec"].(map[string]any)
	refs, _ := spec["references"].(map[string]any)
	total := 0
	for _, bucket := range []string{"tools", "mcp", "skills", "prompts", "subAgents"} {
		items, _ := refs[bucket].([]any)
		total += len(items)
		for _, raw := range items {
			item, _ := raw.(map[string]any)
			name, _ := item["name"].(string)
			kind, _ := item["kind"].(string)
			if kind == kindTool {
				if strings.TrimSpace(name) == "" || containsControlChar(name) {
					t.Fatalf("tool referral name %q violates Registry rules", name)
				}
			} else if !validReferralName(name) {
				t.Fatalf("%s referral name %q violates Registry ValidateName", bucket, name)
			}
		}
	}
	if total == 0 || total > MaxReferrals {
		t.Fatalf("referral count %d out of range", total)
	}
	annotations, _ := spec["annotations"].(map[string]any)
	annotationKeyShape := regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
	for key := range annotations {
		if !annotationKeyShape.MatchString(key) {
			t.Fatalf("annotation key %q violates Registry reverse-DNS grammar", key)
		}
	}
}

func TestBuildPublishArtifactReferralNameValidation(t *testing.T) {
	cases := []struct {
		name   string
		extra  string
		substr []string
	}{
		{
			name:   "skill name too short",
			extra:  `,"skills":[{"kind":"skill","name":"ab","digest":"` + skillPin + `"}]`,
			substr: []string{"base.skills[0]", `"ab"`, "3-63"},
		},
		{
			name:   "mcp name invalid grammar",
			extra:  `,"tools":[{"kind":"mcp","name":"mcp_one","digest":"` + mcpPin + `"}]`,
			substr: []string{"base.tools[0]", `"mcp_one"`, "3-63"},
		},
		{
			name:   "prompt name uppercase",
			extra:  `,"prompts":[{"kind":"prompt","name":"Prompt-One","digest":"` + promptPin + `"}]`,
			substr: []string{"base.prompts[0]", `"Prompt-One"`, "3-63"},
		},
		{
			name:   "subagent name too long",
			extra:  `,"subAgents":[{"kind":"subAgent","name":"` + strings.Repeat("a", 64) + `","digest":"` + agentPin + `"}]`,
			substr: []string{"base.subAgents[0]", "3-63"},
		},
		{
			name:   "tool name control character",
			extra:  `,"tools":[{"kind":"tool","name":"bad\u0001name"}]`,
			substr: []string{"base.tools[0]", "control"},
		},
		{
			name:   "tool name DEL character",
			extra:  `,"tools":[{"kind":"tool","name":"bad\u007fname"}]`,
			substr: []string{"base.tools[0]", "control"},
		},
	}
	hash := "sha256:" + strings.Repeat("56", 32)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := BuildPublishArtifact(context.Background(), nil, "ws-1", "draft-1", 1, hash, storedRevision("sre-triage", inlineBase(tc.extra)), "1.0.0")
			expectDenied(t, err, tc.substr...)
		})
	}
}

func TestBuildPublishArtifactPromptRefNameValidation(t *testing.T) {
	t.Run("model profile ref name", func(t *testing.T) {
		base := `{"modelProfile":{"ref":{"kind":"prompt","name":"ab","digest":"` + validPin + `"}},"instructions":{"inline":"x"}}`
		_, err := BuildPublishArtifact(context.Background(), nil, "ws-1", "draft-1", 1, "sha256:"+strings.Repeat("34", 32), storedRevision("sre-triage", base), "1.0.0")
		expectDenied(t, err, "modelProfile", `"ab"`, "3-63")
	})
	t.Run("instructions ref name", func(t *testing.T) {
		base := `{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"ref":{"kind":"prompt","name":"ab","digest":"` + promptPin + `"}}}`
		_, err := BuildPublishArtifact(context.Background(), nil, "ws-1", "draft-1", 1, "sha256:"+strings.Repeat("56", 32), storedRevision("sre-triage", base), "1.0.0")
		expectDenied(t, err, "instructions", `"ab"`, "3-63")
	})
}

func TestBuildPublishArtifactInstructionsLimit(t *testing.T) {
	hash := "sha256:" + strings.Repeat("78", 32)
	atLimit := strings.Repeat("a", MaxInstructionsBytes)
	base := fmt.Sprintf(`{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"inline":%q}}`, atLimit)
	art, err := BuildPublishArtifact(context.Background(), nil, "ws-1", "draft-1", 1, hash, storedRevision("sre-triage", base), "1.0.0")
	if err != nil {
		t.Fatalf("at-limit instructions rejected: %v", err)
	}
	layer, err := base64.StdEncoding.DecodeString(art.Layers[0].ContentBase64)
	if err != nil || len(layer) != MaxInstructionsBytes {
		t.Fatalf("instructions layer %d bytes, err %v", len(layer), err)
	}
	overLimit := strings.Repeat("a", MaxInstructionsBytes+1)
	overBase := fmt.Sprintf(`{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"inline":%q}}`, overLimit)
	_, err = BuildPublishArtifact(context.Background(), nil, "ws-1", "draft-1", 1, hash, storedRevision("sre-triage", overBase), "1.0.0")
	expectDenied(t, err, "instructions", fmt.Sprintf("%d", MaxInstructionsBytes))
}

func TestBuildPublishArtifactReferralLimit(t *testing.T) {
	entries := make([]string, 0, MaxReferrals+1)
	for i := 0; i <= MaxReferrals; i++ {
		entries = append(entries, fmt.Sprintf(`{"kind":"tool","name":"tool-%03d"}`, i))
	}
	hash := "sha256:" + strings.Repeat("9a", 32)
	atLimit := `{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"inline":"x"},"tools":[` + strings.Join(entries[:MaxReferrals], ",") + `]}`
	if _, err := BuildPublishArtifact(context.Background(), nil, "ws-1", "draft-1", 1, hash, storedRevision("sre-triage", atLimit), "1.0.0"); err != nil {
		t.Fatalf("at-limit referrals rejected: %v", err)
	}
	overLimit := `{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"inline":"x"},"tools":[` + strings.Join(entries, ",") + `]}`
	_, err := BuildPublishArtifact(context.Background(), nil, "ws-1", "draft-1", 1, hash, storedRevision("sre-triage", overLimit), "1.0.0")
	expectDenied(t, err, fmt.Sprintf("%d", MaxReferrals))
}

func TestBuildPublishArtifactDescriptorLimit(t *testing.T) {
	hugeWorkspace := strings.Repeat("w", MaxDescriptorBytes+1)
	_, err := BuildPublishArtifact(context.Background(), nil, hugeWorkspace, "draft-1", 1, "sha256:"+strings.Repeat("bc", 32), storedRevision("sre-triage", inlineBase("")), "1.0.0")
	expectDenied(t, err, "descriptor", fmt.Sprintf("%d", MaxDescriptorBytes))
}

func TestArtifactNameAndVersionValidation(t *testing.T) {
	validNames := []string{"abc", "sre-triage", "a-b-c", strings.Repeat("a", 63)}
	for _, name := range validNames {
		if !validArtifactName(name) {
			t.Fatalf("valid name rejected: %q", name)
		}
	}
	invalidNames := []string{"", "ab", "a", "-abc", "abc-", "Abc", "ab_c", "ab c", strings.Repeat("a", 64)}
	for _, name := range invalidNames {
		if validArtifactName(name) {
			t.Fatalf("invalid name accepted: %q", name)
		}
		_, err := BuildPublishArtifact(context.Background(), nil, "ws-1", "draft-1", 1, "sha256:"+strings.Repeat("56", 32), storedRevision(name, inlineBase("")), "1.0.0")
		expectDenied(t, err, name)
	}

	validVersions := []string{
		"0.1.1", "1.2.3", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-0.3.7", "1.0.0-x.7.z.92",
		"1.0.0+20130313144700", "1.0.0-beta+exp.sha.5114f85", "1.0.0+build-01", "1.0.0-rc.1+build.5",
	}
	for _, v := range validVersions {
		if !validSemver(v) {
			t.Fatalf("valid semver rejected: %q", v)
		}
	}
	invalidVersions := []string{
		"", "v1.2.3", "1.2", "1.2.3.4", "01.2.3", "1.02.3", "1.2.03", "1.2.3-", "1.2.3-01",
		"1.2.3-alpha..1", "1.2.3+build..1", " 1.2.3", "1.2.3 ", "1.2.3-alpha+", "1.2.3+meta_1",
	}
	for _, v := range invalidVersions {
		if validSemver(v) {
			t.Fatalf("invalid semver accepted: %q", v)
		}
		_, err := BuildPublishArtifact(context.Background(), nil, "ws-1", "draft-1", 1, "sha256:"+strings.Repeat("78", 32), storedRevision("sre-triage", inlineBase("")), v)
		var ie *inputError
		if !errors.As(err, &ie) || ie.Status != http.StatusUnprocessableEntity || ie.Type != "invalid-input" {
			t.Fatalf("invalid version %q error: %v", v, err)
		}
	}
}

func TestPublishAlignmentHTTP(t *testing.T) {
	release := "sha256:" + strings.Repeat("ab", 32)

	t.Run("default version and policyPending commit draft", func(t *testing.T) {
		s := newTestStack(t, "author")
		_, id, hash := createDraft(t, s, "sre-triage", pieceJSON("tool", "k", validPin, "clear"))
		pub := &fakePublisher{result: PublishResult{ReleaseDigest: release, PolicyPending: true, PolicyState: "pending"}}
		s.h.deps.Publisher = pub
		body, _ := json.Marshal(map[string]string{"revisionHash": hash})
		rec := s.runWith(t, authz.CapPublish, s.h.publish, http.MethodPost,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/publish", body, nil, map[string]string{"draftId": id})
		if rec.Code != http.StatusCreated {
			t.Fatalf("publish: %d %s", rec.Code, rec.Body.String())
		}
		m := decodeBody(t, rec)
		if m["outcome"] != "published" || m["releaseDigest"] != release || m["policyPending"] != true {
			t.Fatalf("publish body: %s", rec.Body.String())
		}
		if pub.last.Version != "0.1.1" || pub.last.Artifact.Version != "0.1.1" || pub.last.Artifact.Name != "sre-triage" {
			t.Fatalf("handoff version/artifact: %+v", pub.last)
		}
		wantKey := "studio-publish:" + testWorkspace + ":" + id + ":" + hash + ":0.1.1"
		if pub.last.IdempotencyKey != wantKey {
			t.Fatalf("idempotency key = %q, want %q", pub.last.IdempotencyKey, wantKey)
		}
		if len(pub.last.Artifact.Layers) != 1 || len(pub.last.Artifact.Descriptor) == 0 {
			t.Fatalf("handoff artifact incomplete: %+v", pub.last.Artifact)
		}
		spec := decodeMap(t, pub.last.Artifact.Descriptor)["spec"].(map[string]any)
		if spec["version"] != "0.1.1" || spec["name"] != "sre-triage" {
			t.Fatalf("descriptor identity: %s", pub.last.Artifact.Descriptor)
		}
		if spec["description"] != "default test profile" {
			t.Fatalf("descriptor description: %s", pub.last.Artifact.Descriptor)
		}
		rec = s.runWith(t, authz.CapDraftsRead, s.h.getDraft, http.MethodGet,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id, nil, nil, map[string]string{"draftId": id})
		d := decodeBody(t, rec)
		if d["status"] != "published" || d["published_digest"] != release {
			t.Fatalf("policyPending commit must publish draft: %s", rec.Body.String())
		}
	})

	t.Run("explicit version override", func(t *testing.T) {
		s := newTestStack(t, "author")
		_, id, hash := createDraft(t, s, "sre-triage", pieceJSON("tool", "k", validPin, "clear"))
		pub := &fakePublisher{result: PublishResult{ReleaseDigest: release}}
		s.h.deps.Publisher = pub
		body, _ := json.Marshal(map[string]string{"revisionHash": hash, "version": "2.3.4"})
		rec := s.runWith(t, authz.CapPublish, s.h.publish, http.MethodPost,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/publish", body, nil, map[string]string{"draftId": id})
		if rec.Code != http.StatusCreated {
			t.Fatalf("publish: %d %s", rec.Code, rec.Body.String())
		}
		if pub.last.Version != "2.3.4" || pub.last.Artifact.Version != "2.3.4" {
			t.Fatalf("override handoff: %+v", pub.last)
		}
		spec := decodeMap(t, pub.last.Artifact.Descriptor)["spec"].(map[string]any)
		if spec["version"] != "2.3.4" {
			t.Fatalf("descriptor version: %s", pub.last.Artifact.Descriptor)
		}
		if _, present := decodeBody(t, rec)["policyPending"]; present {
			t.Fatalf("policyPending should be omitted when false: %s", rec.Body.String())
		}
	})

	t.Run("invalid version is 422 invalid-input", func(t *testing.T) {
		s := newTestStack(t, "author")
		_, id, hash := createDraft(t, s, "sre-triage", pieceJSON("tool", "k", validPin, "clear"))
		pub := &fakePublisher{result: PublishResult{ReleaseDigest: release}}
		s.h.deps.Publisher = pub
		body, _ := json.Marshal(map[string]string{"revisionHash": hash, "version": "v2.3.4"})
		rec := s.runWith(t, authz.CapPublish, s.h.publish, http.MethodPost,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/publish", body, nil, map[string]string{"draftId": id})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("invalid version: %d %s", rec.Code, rec.Body.String())
		}
		if typ := problemType(t, rec); !strings.Contains(typ, "invalid-input") {
			t.Fatalf("problem type: %s", typ)
		}
		if pub.calls != 0 {
			t.Fatalf("publisher called for invalid version")
		}
	})

	t.Run("invalid artifact name is 409 naming name", func(t *testing.T) {
		s := newTestStack(t, "author")
		_, id, hash := createDraft(t, s, "ab", pieceJSON("tool", "k", validPin, "clear"))
		body, _ := json.Marshal(map[string]string{"revisionHash": hash})
		rec := s.runWith(t, authz.CapPublish, s.h.publish, http.MethodPost,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/publish", body, nil, map[string]string{"draftId": id})
		if rec.Code != http.StatusConflict {
			t.Fatalf("invalid name: %d %s", rec.Code, rec.Body.String())
		}
		if typ := problemType(t, rec); !strings.Contains(typ, "studio-not-publishable") {
			t.Fatalf("problem type: %s", typ)
		}
		if detail, _ := decodeBody(t, rec)["detail"].(string); !strings.Contains(detail, "ab") {
			t.Fatalf("detail must name %q: %s", "ab", rec.Body.String())
		}
	})

	t.Run("forbidden maps to 403 studio-forbidden", func(t *testing.T) {
		s := newTestStack(t, "author")
		_, id, hash := createDraft(t, s, "sre-triage", pieceJSON("tool", "k", validPin, "clear"))
		s.h.deps.Publisher = &fakePublisher{err: &PublishForbiddenError{Detail: "missing publish capability"}}
		body, _ := json.Marshal(map[string]string{"revisionHash": hash})
		rec := s.runWith(t, authz.CapPublish, s.h.publish, http.MethodPost,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/publish", body, nil, map[string]string{"draftId": id})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("forbidden: %d %s", rec.Code, rec.Body.String())
		}
		if typ := problemType(t, rec); !strings.Contains(typ, "studio-forbidden") {
			t.Fatalf("problem type: %s", typ)
		}
		if detail, _ := decodeBody(t, rec)["detail"].(string); !strings.Contains(detail, "missing publish capability") {
			t.Fatalf("detail: %s", rec.Body.String())
		}
	})

	t.Run("nil resolver is 503 unavailable", func(t *testing.T) {
		s := newTestStack(t, "author")
		_, id, hash := createDraft(t, s, "sre-triage", pieceJSON("tool", "k", validPin, "clear"))
		s.h.deps.PromptResolver = nil
		pub := &fakePublisher{result: PublishResult{ReleaseDigest: release}}
		s.h.deps.Publisher = pub
		body, _ := json.Marshal(map[string]string{"revisionHash": hash})
		rec := s.runWith(t, authz.CapPublish, s.h.publish, http.MethodPost,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/publish", body, nil, map[string]string{"draftId": id})
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil resolver: %d %s", rec.Code, rec.Body.String())
		}
		if typ := problemType(t, rec); !strings.Contains(typ, "studio-publish-unavailable") {
			t.Fatalf("problem type: %s", typ)
		}
		if pub.calls != 0 {
			t.Fatalf("publisher called despite unresolved artifact")
		}
	})

	t.Run("unresolvable prompt is 409 naming piece", func(t *testing.T) {
		s := newTestStack(t, "author")
		_, id, hash := createDraft(t, s, "sre-triage", pieceJSON("tool", "k", validPin, "clear"))
		s.resolver.err = fmt.Errorf("%w: tombstoned", ErrPromptUnresolvable)
		pub := &fakePublisher{result: PublishResult{ReleaseDigest: release}}
		s.h.deps.Publisher = pub
		body, _ := json.Marshal(map[string]string{"revisionHash": hash})
		rec := s.runWith(t, authz.CapPublish, s.h.publish, http.MethodPost,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/publish", body, nil, map[string]string{"draftId": id})
		if rec.Code != http.StatusConflict {
			t.Fatalf("unresolvable: %d %s", rec.Code, rec.Body.String())
		}
		if typ := problemType(t, rec); !strings.Contains(typ, "studio-not-publishable") {
			t.Fatalf("problem type: %s", typ)
		}
		if detail, _ := decodeBody(t, rec)["detail"].(string); !strings.Contains(detail, "profile") {
			t.Fatalf("detail must name piece: %s", rec.Body.String())
		}
		if pub.calls != 0 {
			t.Fatalf("publisher called despite unresolvable prompt")
		}
	})
}

func TestPublishRequestBodyIsCompactJSON(t *testing.T) {
	art, err := BuildPublishArtifact(context.Background(), nil, "ws-1", "draft-1", 1, "sha256:"+strings.Repeat("90", 32), storedRevision("sre-triage", inlineBase("")), "1.0.0")
	if err != nil {
		t.Fatalf("BuildPublishArtifact: %v", err)
	}
	if bytes.ContainsAny(art.Descriptor, "\n\t ") {
		t.Fatalf("descriptor is not compact: %s", art.Descriptor)
	}
}
