// Prompt-artifact resolution over Core's C1 surface: the run
// definition's model-profile referral resolves to the registry prompt
// descriptor (identity + model hints), reached through Core's resolve
// and artifact-detail proxies — the studio never speaks to the
// registry or to OCI directly (D-13).
package coreclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// ErrPieceUnresolvable reports a pinned referral piece the registry
// cannot serve: absent from the workspace, tombstoned, digest drift,
// or a pin on a non-latest version (the C1 detail surface serves
// latest descriptors only). Fatal for the run — never a silent drop.
var ErrPieceUnresolvable = errors.New("coreclient: referral piece unresolvable")

// PromptModelHints carries the descriptor's model constraints: the
// providers a concrete override must name. Temperature and other hint
// dimensions are advisory and not enforced at resolution.
type PromptModelHints struct {
	Providers []string `json:"providers,omitempty"`
}

// PromptTemplate is one named prompt template body.
type PromptTemplate struct {
	Name string `json:"name"`
	Body string `json:"body"`
}

// PromptArtifact is the resolved prompt descriptor subset the
// definition resolution consumes.
type PromptArtifact struct {
	Name        string
	Description string
	// Digest is the resolved version digest — verified equal to the
	// pinned digest before return.
	Digest     string
	ModelHints *PromptModelHints `json:"-"`
	Templates  []PromptTemplate  `json:"-"`
}

// promptDescriptor is the registry descriptor JSON shape.
type promptDescriptor struct {
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Templates   []PromptTemplate  `json:"templates"`
	ModelHints  *PromptModelHints `json:"modelHints,omitempty"`
}

// promptDetail is the artifact-detail subset read back from the
// Core-proxied registry detail: the descriptor and the version entries
// the pinned digest must be found among.
type promptDetail struct {
	Descriptor json.RawMessage `json:"descriptor"`
	Versions   []struct {
		Digest string `json:"digest"`
	} `json:"versions"`
}

// FetchPromptArtifact resolves a pinned prompt referral (§4.4): the
// resolve proxy confirms the (name, digest) pin exists in the
// workspace, then the artifact detail supplies the descriptor body —
// the registry serves the latest version's descriptor, so a pin on a
// non-latest version is refused rather than silently mis-resolved.
func (c *Client) FetchPromptArtifact(ctx context.Context, workspaceID, name, digest string) (PromptArtifact, error) {
	q := url.Values{"workspace": {workspaceID}, "type": {"prompt"}, "name": {name}, "digest": {digest}}
	status, body, err := c.get(ctx, "/v1/resolve", q)
	if err != nil {
		return PromptArtifact{}, err
	}
	if status == http.StatusNotFound || status == http.StatusGone {
		return PromptArtifact{}, fmt.Errorf("%w: prompt %q (%s): status %d", ErrPieceUnresolvable, name, digest, status)
	}
	if status != http.StatusOK {
		return PromptArtifact{}, fmt.Errorf("coreclient: resolve prompt %q: status %d: %s", name, status, truncate(body))
	}
	var res Resolution
	if err := json.Unmarshal(body, &res); err != nil {
		return PromptArtifact{}, fmt.Errorf("coreclient: resolve prompt decode: %w", err)
	}
	if res.Digest != digest {
		return PromptArtifact{}, fmt.Errorf("%w: resolved digest %s does not match pinned %s", ErrPieceUnresolvable, res.Digest, digest)
	}
	status, body, err = c.get(ctx, "/v1/artifacts/"+res.ArtifactID, url.Values{"workspace": {workspaceID}})
	if err != nil {
		return PromptArtifact{}, err
	}
	if status == http.StatusNotFound || status == http.StatusGone {
		return PromptArtifact{}, fmt.Errorf("%w: artifact %s: status %d", ErrPieceUnresolvable, res.ArtifactID, status)
	}
	if status != http.StatusOK {
		return PromptArtifact{}, fmt.Errorf("coreclient: artifact detail %s: status %d: %s", res.ArtifactID, status, truncate(body))
	}
	var detail promptDetail
	if err := json.Unmarshal(body, &detail); err != nil {
		return PromptArtifact{}, fmt.Errorf("coreclient: artifact detail decode: %w", err)
	}
	if len(detail.Descriptor) == 0 {
		return PromptArtifact{}, fmt.Errorf("%w: artifact %s carries no descriptor", ErrPieceUnresolvable, res.ArtifactID)
	}
	latest := ""
	for _, v := range detail.Versions {
		if v.Digest != "" {
			latest = v.Digest
			break
		}
	}
	if latest == "" {
		// No versions array, no verification: the pinned digest could
		// not be checked against the served (latest) descriptor, so
		// serving it would be a silent latest-substitution. Fail closed.
		return PromptArtifact{}, fmt.Errorf("%w: artifact %s carries no resolvable versions; pinned digest %s cannot be verified", ErrPieceUnresolvable, res.ArtifactID, digest)
	}
	if latest != digest {
		return PromptArtifact{}, fmt.Errorf("%w: pinned digest %s is not the artifact's latest version %s; the C1 surface serves latest descriptors only", ErrPieceUnresolvable, digest, latest)
	}
	var desc promptDescriptor
	if err := json.Unmarshal(detail.Descriptor, &desc); err != nil {
		return PromptArtifact{}, fmt.Errorf("coreclient: prompt descriptor decode: %w", err)
	}
	return PromptArtifact{
		Name:        desc.Name,
		Description: desc.Description,
		Digest:      digest,
		ModelHints:  desc.ModelHints,
		Templates:   desc.Templates,
	}, nil
}
