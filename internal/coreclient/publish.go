// Core publish handoff (design-core §6.3, design-studio §3.4): Studio is a
// C1 client like wftctl/CI and posts the inline C3 artifact to Core's publish
// orchestrator. Core mediates Registry staging and the Gate pre-check; the
// 201 release digest is written back onto the draft by composition.
package coreclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/weftplane/weftplane-studio/internal/composition"
)

var releaseDigestShape = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

var _ composition.Publisher = (*Client)(nil)

type publishRequestBody struct {
	Type     string                      `json:"type"`
	Artifact composition.PublishArtifact `json:"artifact"`
	Labels   map[string]string           `json:"labels,omitempty"`
}

type publishResponseBody struct {
	ReleaseDigest string `json:"releaseDigest"`
	Digest        string `json:"digest"`
	PolicyState   string `json:"policyState"`
	PolicyPending bool   `json:"policyPending"`
}

type publishProblemBody struct {
	Type    string   `json:"type"`
	Title   string   `json:"title"`
	Detail  string   `json:"detail"`
	RuleIDs []string `json:"ruleIds"`
}

func problemSlug(typ string) string {
	typ = strings.TrimSpace(typ)
	typ = strings.TrimRight(typ, "/")
	if i := strings.LastIndexByte(typ, '/'); i >= 0 {
		return typ[i+1:]
	}
	return typ
}

func parsePublishProblem(body []byte) (slug, detail string, ruleIDs []string) {
	var p publishProblemBody
	_ = json.Unmarshal(body, &p)
	slug = problemSlug(p.Type)
	detail = p.Detail
	if detail == "" {
		detail = p.Title
	}
	return slug, detail, p.RuleIDs
}

// PublishDraft posts the inline artifact to /v1/workspaces/{ws}/publishes
// with the caller's idempotency key. Core stages it in Registry, runs the
// Gate pre-check, and commits synchronously; policyPending in the 201 marks
// a committed release whose pre-check is still pending.
func (c *Client) PublishDraft(ctx context.Context, in composition.PublishInput) (composition.PublishResult, error) {
	artifact := in.Artifact
	if artifact.Version == "" {
		artifact.Version = in.Version
	}
	body, err := json.Marshal(publishRequestBody{
		Type:     "agent",
		Artifact: artifact,
		Labels: map[string]string{
			"studio.workspace":     in.WorkspaceID,
			"studio.draft":         in.DraftID,
			"studio.revision":      strconv.Itoa(in.Revision),
			"studio.revision-hash": in.RevisionHash,
		},
	})
	if err != nil {
		return composition.PublishResult{}, err
	}
	path := "/v1/workspaces/" + url.PathEscape(in.WorkspaceID) + "/publishes"
	headers := map[string]string{}
	if in.IdempotencyKey != "" {
		headers["Idempotency-Key"] = in.IdempotencyKey
	}
	status, respBody, err := c.post(ctx, path, body, headers)
	if err != nil {
		return composition.PublishResult{}, err
	}
	if status == http.StatusAccepted {
		return composition.PublishResult{Pending: true}, nil
	}
	if status >= 200 && status < 300 {
		var r publishResponseBody
		if err := json.Unmarshal(respBody, &r); err != nil {
			return composition.PublishResult{}, fmt.Errorf("coreclient: publish decode: %w", err)
		}
		digest := r.ReleaseDigest
		if digest == "" {
			digest = r.Digest
		}
		if !releaseDigestShape.MatchString(digest) {
			return composition.PublishResult{}, fmt.Errorf("coreclient: publish response carries no valid releaseDigest")
		}
		return composition.PublishResult{
			ReleaseDigest: digest,
			PolicyPending: r.PolicyPending || r.PolicyState == "pending",
			PolicyState:   r.PolicyState,
		}, nil
	}
	switch status {
	case http.StatusUnprocessableEntity:
		slug, detail, ruleIDs := parsePublishProblem(respBody)
		if slug == "policy-denied" {
			return composition.PublishResult{}, &composition.PublishDeniedError{Detail: detail, RuleIDs: ruleIDs}
		}
		return composition.PublishResult{}, &composition.PublishDeniedError{Detail: detail}
	case http.StatusConflict:
		_, detail, _ := parsePublishProblem(respBody)
		return composition.PublishResult{}, &composition.PublishDeniedError{Detail: detail}
	case http.StatusUnauthorized, http.StatusForbidden:
		_, detail, _ := parsePublishProblem(respBody)
		return composition.PublishResult{}, &composition.PublishForbiddenError{Detail: detail}
	case http.StatusNotFound:
		if IsProblemBody(respBody) {
			_, detail, _ := parsePublishProblem(respBody)
			return composition.PublishResult{}, &composition.PublishDeniedError{Detail: detail}
		}
		return composition.PublishResult{}, fmt.Errorf("%w: Core publish route not mounted", ErrUnavailable)
	case http.StatusServiceUnavailable:
		slug, _, _ := parsePublishProblem(respBody)
		if slug == "policy-precheck-unavailable" || strings.Contains(string(respBody), "policy-precheck-unavailable") {
			return composition.PublishResult{}, fmt.Errorf("%w: %s", composition.ErrPublishPrecheckUnavailable, TruncateProblem(respBody))
		}
		return composition.PublishResult{}, fmt.Errorf("%w: publish status %d: %s", ErrUnavailable, status, truncate(respBody))
	default:
		return composition.PublishResult{}, fmt.Errorf("%w: publish status %d: %s", ErrUnavailable, status, truncate(respBody))
	}
}
