package executor

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/weftplane/weftplane-studio/internal/coreclient"
)

// fakePromptArtifacts is the resolution seam's fake: it records the
// (name, digest) pins it was asked for and returns a canned artifact or
// error — no network, no core.
type fakePromptArtifacts struct {
	calls []string
	art   coreclient.PromptArtifact
	err   error
}

func (f *fakePromptArtifacts) FetchPromptArtifact(_ context.Context, _ string, name, digest string) (coreclient.PromptArtifact, error) {
	f.calls = append(f.calls, name+"@"+digest)
	if f.err != nil {
		return coreclient.PromptArtifact{}, f.err
	}
	return f.art, nil
}

func envelopeBody(t *testing.T, modelProfile, instructions string) []byte {
	t.Helper()
	return []byte(`{"schemaVersion":"1","name":"cand","base":{` +
		`"modelProfile":` + modelProfile + `,` +
		`"instructions":` + instructions + `}}`)
}

func manifestMP(name, provider, model string, hasOverrides bool) manifestModelProfile {
	return manifestModelProfile{Name: name, Provider: provider, Model: model, HasOverrides: hasOverrides}
}

func TestResolveEnvelope_ModelProfileReferralHappy(t *testing.T) {
	fake := &fakePromptArtifacts{art: coreclient.PromptArtifact{
		Name: "triage-prompt", Description: "d",
		ModelHints: &coreclient.PromptModelHints{Providers: []string{"Gateway", "openai"}},
	}}
	body := envelopeBody(t,
		`{"ref":{"kind":"prompt","name":"triage-prompt","digest":"sha256:aa"}}`,
		`{"inline":"do the thing"}`)
	flat, err := resolveEnvelope(context.Background(), fake, "ws", manifestMP("triage-prompt", "Gateway", "claude-haiku-5-5", true), body)
	if err != nil {
		t.Fatalf("resolveEnvelope: %v", err)
	}
	if len(fake.calls) != 1 || fake.calls[0] != "triage-prompt@sha256:aa" {
		t.Fatalf("registry called with %v, want exactly triage-prompt@sha256:aa", fake.calls)
	}
	if !strings.Contains(string(flat), `"provider":"Gateway"`) || !strings.Contains(string(flat), `"model":"claude-haiku-5-5"`) {
		t.Fatalf("flat spec missing the concrete profile: %s", flat)
	}
	if !strings.Contains(string(flat), `"inline":"do the thing"`) {
		t.Fatalf("flat spec missing inline instructions: %s", flat)
	}
}

func TestResolveEnvelope_NilRegistryRefused(t *testing.T) {
	body := envelopeBody(t,
		`{"ref":{"kind":"prompt","name":"p","digest":"sha256:aa"}}`,
		`{"inline":"x"}`)
	_, err := resolveEnvelope(context.Background(), nil, "ws", manifestMP("p", "Gateway", "m", true), body)
	if !errors.Is(err, ErrDefinitionUnresolvable) || !strings.Contains(err.Error(), "no registry client wired") {
		t.Fatalf("want ErrDefinitionUnresolvable no-registry, got %v", err)
	}
}

func TestResolveEnvelope_ManifestNameMismatchRefused(t *testing.T) {
	body := envelopeBody(t,
		`{"ref":{"kind":"prompt","name":"pinned","digest":"sha256:aa"}}`,
		`{"inline":"x"}`)
	_, err := resolveEnvelope(context.Background(), &fakePromptArtifacts{}, "ws", manifestMP("other", "Gateway", "m", true), body)
	if !errors.Is(err, ErrDefinitionUnresolvable) || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("want name-mismatch refusal, got %v", err)
	}
}

func TestResolveEnvelope_MissingOverridesRefused(t *testing.T) {
	body := envelopeBody(t,
		`{"ref":{"kind":"prompt","name":"p","digest":"sha256:aa"}}`,
		`{"inline":"x"}`)
	_, err := resolveEnvelope(context.Background(), &fakePromptArtifacts{}, "ws", manifestMP("p", "", "", false), body)
	if !errors.Is(err, ErrDefinitionUnresolvable) || !strings.Contains(err.Error(), "overrides must carry") {
		t.Fatalf("want missing-overrides refusal, got %v", err)
	}
}

func TestResolveEnvelope_ProviderNotInHintsRefused(t *testing.T) {
	fake := &fakePromptArtifacts{art: coreclient.PromptArtifact{
		Name:       "p",
		ModelHints: &coreclient.PromptModelHints{Providers: []string{"openai"}},
	}}
	body := envelopeBody(t,
		`{"ref":{"kind":"prompt","name":"p","digest":"sha256:aa"}}`,
		`{"inline":"x"}`)
	_, err := resolveEnvelope(context.Background(), fake, "ws", manifestMP("p", "Gateway", "m", true), body)
	if !errors.Is(err, ErrDefinitionUnresolvable) || !strings.Contains(err.Error(), "not among the artifact's model hints") {
		t.Fatalf("want provider-not-in-hints refusal, got %v", err)
	}
}

func TestResolveEnvelope_InlineOverridesConflictRefused(t *testing.T) {
	body := envelopeBody(t,
		`{"inline":{"provider":"Gateway","model":"m"}}`,
		`{"inline":"x"}`)
	_, err := resolveEnvelope(context.Background(), &fakePromptArtifacts{}, "ws", manifestMP("p", "Gateway", "m", true), body)
	if !errors.Is(err, ErrDefinitionUnresolvable) || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("want inline+overrides conflict refusal, got %v", err)
	}
}

func TestResolveEnvelope_EmptyDigestModelProfilePinRefused(t *testing.T) {
	// An empty pin digest + a detail with no versions array resolves
	// silently to latest downstream — the pin is unverifiable, so the
	// resolution refuses before any wire call.
	fake := &fakePromptArtifacts{}
	body := envelopeBody(t,
		`{"ref":{"kind":"prompt","name":"p","digest":""}}`,
		`{"inline":"x"}`)
	_, err := resolveEnvelope(context.Background(), fake, "ws", manifestMP("p", "Gateway", "m", true), body)
	if !errors.Is(err, ErrDefinitionUnresolvable) || !strings.Contains(err.Error(), "carries no digest") {
		t.Fatalf("want empty-digest pin refusal, got %v", err)
	}
	if len(fake.calls) != 0 {
		t.Fatalf("registry must not be called for an unverifiable pin, got %v", fake.calls)
	}
}

func TestResolveEnvelope_EmptyDigestInstructionsPinRefused(t *testing.T) {
	fake := &fakePromptArtifacts{}
	body := envelopeBody(t,
		`{"inline":{"provider":"Gateway","model":"m"}}`,
		`{"ref":{"kind":"prompt","name":"p","digest":""}}`)
	_, err := resolveEnvelope(context.Background(), fake, "ws", manifestMP("p", "", "", false), body)
	if !errors.Is(err, ErrDefinitionUnresolvable) || !strings.Contains(err.Error(), "carries no digest") {
		t.Fatalf("want empty-digest instructions pin refusal, got %v", err)
	}
	if len(fake.calls) != 0 {
		t.Fatalf("registry must not be called for an unverifiable pin, got %v", fake.calls)
	}
}

func TestResolveEnvelope_InstructionsReferralInlinesSingleTemplate(t *testing.T) {
	fake := &fakePromptArtifacts{art: coreclient.PromptArtifact{
		Name:      "p",
		Templates: []coreclient.PromptTemplate{{Name: "t", Body: "the body"}},
	}}
	body := envelopeBody(t,
		`{"inline":{"provider":"Gateway","model":"m"}}`,
		`{"ref":{"kind":"prompt","name":"p","digest":"sha256:aa"}}`)
	flat, err := resolveEnvelope(context.Background(), fake, "ws", manifestMP("p", "", "", false), body)
	if err != nil {
		t.Fatalf("resolveEnvelope: %v", err)
	}
	if !strings.Contains(string(flat), `"inline":"the body"`) {
		t.Fatalf("flat spec missing inlined template body: %s", flat)
	}
}

func TestResolveCandidate_FlatPassThroughCanonicalizes(t *testing.T) {
	fake := &fakePromptArtifacts{}
	flatA := []byte(`{"instructions":{"inline":"hi"},"modelProfile":{"model":"m","provider":"Gateway"}}`)
	flatB := []byte(`{"modelProfile":{"provider":"Gateway","model":"m"},"instructions":{"inline":"hi"}}`)
	_, digestA, err := resolveCandidate(context.Background(), fake, "ws", manifestModelProfile{}, flatA)
	if err != nil {
		t.Fatalf("resolveCandidate flat A: %v", err)
	}
	_, digestB, err := resolveCandidate(context.Background(), fake, "ws", manifestModelProfile{}, flatB)
	if err != nil {
		t.Fatalf("resolveCandidate flat B: %v", err)
	}
	if digestA != digestB {
		t.Fatalf("canonicalization not stable across key order: %s vs %s", digestA, digestB)
	}
	if len(digestA) != len("sha256:")+64 || !strings.HasPrefix(digestA, "sha256:") {
		t.Fatalf("digest %q is not sha256:<64 hex>", digestA)
	}
	if len(fake.calls) != 0 {
		t.Fatalf("flat pass-through must not consult the registry, got %v", fake.calls)
	}
}

func TestResolveCandidate_EnvelopeDigestOverResolvedFlat(t *testing.T) {
	fake := &fakePromptArtifacts{art: coreclient.PromptArtifact{
		Name: "p", Description: "d",
		ModelHints: &coreclient.PromptModelHints{Providers: []string{"Gateway"}},
	}}
	body := envelopeBody(t,
		`{"ref":{"kind":"prompt","name":"p","digest":"sha256:aa"}}`,
		`{"inline":"x"}`)
	_, digest, err := resolveCandidate(context.Background(), fake, "ws", manifestMP("p", "Gateway", "m", true), body)
	if err != nil {
		t.Fatalf("resolveCandidate envelope: %v", err)
	}
	if !strings.HasPrefix(digest, "sha256:") {
		t.Fatalf("digest %q not a sha256 pin", digest)
	}
}
