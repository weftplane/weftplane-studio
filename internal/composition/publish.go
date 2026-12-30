// The publish state machine: re-validate pins, ask the policy layer per
// piece, then either commit (201), park pending (202), or refuse with
// the offending piece named (409). Studio forwards; Core mediates; Gate
// rules apply unchanged — no bypass exists on this surface.
package composition

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/weftplane/weftplane-studio/internal/httpx"
	"github.com/weftplane/weftplane-studio/internal/store"
)

type publishRequest struct {
	RevisionHash *string `json:"revisionHash"`
	Version      *string `json:"version"`
}

type publishOutcomeJSON struct {
	Outcome       string `json:"outcome"`
	Revision      int    `json:"revision"`
	ReleaseDigest string `json:"releaseDigest,omitempty"`
	PolicyPending bool   `json:"policyPending,omitempty"`
}

type publishPendingJSON struct {
	Status string `json:"status"`
}

// PublishInput is the revision handoff to the Core publish orchestrator.
type PublishInput struct {
	WorkspaceID    string
	DraftID        string
	RevisionHash   string
	Revision       int
	RevisionBody   []byte
	Version        string
	Artifact       PublishArtifact
	IdempotencyKey string
}

// PublishResult is Core's synchronous or policy-pending answer. Pending
// parks the draft in publishing; a committed result carries the Core
// release digest written back to the draft. PolicyPending marks a
// committed release whose Gate pre-check is still pending.
type PublishResult struct {
	ReleaseDigest string
	Pending       bool
	PolicyPending bool
	PolicyState   string
}

// Publisher is the Core-mediated publish handoff (design-core §6.3).
type Publisher interface {
	PublishDraft(ctx context.Context, in PublishInput) (PublishResult, error)
}

// PublishDeniedError is Core's 422 policy-denied / validation-failed
// refusal and 409 version conflict; RuleIDs carry the Gate rules that fired.
type PublishDeniedError struct {
	Detail  string
	RuleIDs []string
}

func (e *PublishDeniedError) Error() string {
	if e.Detail != "" {
		return e.Detail
	}
	return "publish policy denied"
}

// PublishConflictError names Core's 409 refusal; it is the same refused
// envelope as PublishDeniedError and maps to studio-not-publishable.
type PublishConflictError = PublishDeniedError

// PublishForbiddenError is Core's 401/403 refusal from authorization.
type PublishForbiddenError struct {
	Detail string
}

func (e *PublishForbiddenError) Error() string {
	if e.Detail != "" {
		return e.Detail
	}
	return "publish forbidden"
}

// ErrPublishPrecheckUnavailable is Core's retryable 503 when the
// workspace has publish.fail-closed=true and Gate is unreachable.
var ErrPublishPrecheckUnavailable = errors.New("composition: policy pre-check unavailable")

func (h *handlers) publish(w http.ResponseWriter, r *http.Request) {
	ws := r.PathValue("workspaceId")
	draftID := r.PathValue("draftId")
	raw, ok := h.readBody(w, r)
	if !ok {
		return
	}
	createdBy, ok := callerID(r)
	if !ok {
		writeUnauthenticated(w, r)
		return
	}
	if h.replayAnswers(w, r, scopePublish+":"+ws+":"+draftID+":"+createdBy, raw) {
		return
	}
	var req publishRequest
	if err := json.Unmarshal(raw, &req); err != nil || req.RevisionHash == nil || *req.RevisionHash == "" {
		failInput(w, r, "revisionHash is required")
		return
	}
	if !digestShape.MatchString(*req.RevisionHash) {
		failInput(w, r, "revisionHash must be a sha256 digest")
		return
	}
	if req.Version != nil && !validSemver(*req.Version) {
		h.fail(w, r, invalidVersionError())
		return
	}
	rev, err := h.deps.Backend.GetRevisionByHash(r.Context(), ws, draftID, *req.RevisionHash)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if !h.revalidatePins(w, r, rev.Body) {
		return
	}
	name, err := revisionArtifactName(rev.Body)
	if err != nil {
		h.publishError(w, r, err)
		return
	}
	if err := validateArtifactNameError(name); err != nil {
		h.publishError(w, r, err)
		return
	}
	version := "0.1." + strconv.Itoa(rev.Revision)
	if req.Version != nil {
		version = *req.Version
	}

	verdict := PolicyClear
	releaseDigest := ""
	policyPending := false
	if pub := h.publisher(); pub != nil {
		artifact, err := BuildPublishArtifact(r.Context(), h.deps.PromptResolver, ws, draftID, rev.Revision, *req.RevisionHash, rev.Body, version)
		if err != nil {
			h.publishError(w, r, err)
			return
		}
		key, _ := idempotencyKey(r)
		if key == "" {
			key = "studio-publish:" + ws + ":" + draftID + ":" + *req.RevisionHash + ":" + version
		}
		res, err := pub.PublishDraft(r.Context(), PublishInput{
			WorkspaceID: ws, DraftID: draftID, RevisionHash: *req.RevisionHash,
			Revision: rev.Revision, RevisionBody: rev.Body, Version: version,
			Artifact: artifact, IdempotencyKey: key,
		})
		if err != nil {
			h.publishError(w, r, err)
			return
		}
		if res.Pending {
			verdict = PolicyPending
		} else {
			if res.ReleaseDigest == "" {
				h.publishError(w, r, errors.New("core publish returned no releaseDigest"))
				return
			}
			releaseDigest = res.ReleaseDigest
			policyPending = res.PolicyPending
		}
	} else {
		pieces, err := piecesOfBody(rev.Body)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		for _, p := range pieces {
			v, reason := checkPiece(h.policy(), r.Context(), ws, PieceRef{Kind: p.Kind, Name: p.Name, Digest: p.Digest})
			if v == PolicyFailed {
				detail := "publish refused: a referral piece failed its policy check"
				body := marshalPieceProblem("studio-not-publishable", http.StatusConflict, detail, namedPiece{
					Kind: p.Kind, Name: p.Name, Digest: p.Digest, Reason: reason,
				}, r)
				writeJSON(w, http.StatusConflict, json.RawMessage(body))
				return
			}
			if v == PolicyPending {
				verdict = PolicyPending
			}
		}
	}

	row, err := h.deps.Backend.ApplyPublish(r.Context(), store.PublishParams{
		WorkspaceID: ws, DraftID: draftID, RevisionHash: *req.RevisionHash,
		Revision: rev.Revision, Verdict: string(verdict), ReleaseDigest: releaseDigest, At: h.nowUTC(),
	})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if verdict == PolicyPending {
		body, _ := json.Marshal(publishPendingJSON{Status: "pending"})
		h.recordIdempotency(r, scopePublish+":"+ws+":"+draftID+":"+createdBy, raw, http.StatusAccepted, body)
		writeJSON(w, http.StatusAccepted, json.RawMessage(body))
		return
	}
	if row.PublishedDigest != nil && *row.PublishedDigest != "" {
		releaseDigest = *row.PublishedDigest
	}
	body, _ := json.Marshal(publishOutcomeJSON{Outcome: "published", Revision: row.Revision, ReleaseDigest: releaseDigest, PolicyPending: policyPending})
	h.recordIdempotency(r, scopePublish+":"+ws+":"+draftID+":"+createdBy, raw, http.StatusCreated, body)
	writeJSON(w, http.StatusCreated, json.RawMessage(body))
}

func (h *handlers) publishError(w http.ResponseWriter, r *http.Request, err error) {
	var ie *inputError
	if errors.As(err, &ie) {
		h.fail(w, r, err)
		return
	}
	var denied *PublishDeniedError
	if errors.As(err, &denied) {
		body := marshalPolicyDeniedProblem(denied.Detail, denied.RuleIDs, r)
		writeJSON(w, http.StatusConflict, json.RawMessage(body))
		return
	}
	var forbidden *PublishForbiddenError
	if errors.As(err, &forbidden) {
		detail := forbidden.Detail
		if detail == "" {
			detail = "publish forbidden"
		}
		httpxProblem(w, r, "studio-forbidden", http.StatusForbidden, detail)
		return
	}
	if errors.Is(err, ErrPublishPrecheckUnavailable) {
		httpxProblem(w, r, "policy-precheck-unavailable", http.StatusServiceUnavailable,
			"Gate publish pre-check unavailable while publish.fail-closed is set; retry later")
		return
	}
	httpxProblem(w, r, "studio-publish-unavailable", http.StatusServiceUnavailable,
		"the Core publish handoff is unavailable")
}

func marshalPolicyDeniedProblem(detail string, ruleIDs []string, r *http.Request) []byte {
	if detail == "" {
		detail = "publish refused by policy"
	}
	body := struct {
		Type      string   `json:"type"`
		Title     string   `json:"title"`
		Status    int      `json:"status"`
		Detail    string   `json:"detail,omitempty"`
		RequestID string   `json:"requestId,omitempty"`
		RuleIDs   []string `json:"ruleIds,omitempty"`
	}{
		Type:      "https://weftplane.io/problems/studio-not-publishable",
		Title:     problemTitle("studio-not-publishable"),
		Status:    http.StatusConflict,
		Detail:    detail,
		RequestID: httpx.RequestID(r),
		RuleIDs:   ruleIDs,
	}
	b, _ := json.Marshal(body)
	return b
}

// revalidatePins re-runs the pin matrix over the stored revision body:
// a draft is publishable only if every digest still holds at commit
// time. Stored bodies are validated at save, so this trips only on
// out-of-band tampering — and names the piece if it does.
func (h *handlers) revalidatePins(w http.ResponseWriter, r *http.Request, body []byte) bool {
	pieces, err := piecesOfBody(body)
	if err != nil {
		h.fail(w, r, err)
		return false
	}
	for _, p := range pieces {
		if p.Digest == digestExternal {
			if p.Kind != kindTool {
				writePieceProblem(w, r, "studio-pin-invalid", http.StatusUnprocessableEntity,
					"publish re-validation failed", namedPiece{
						Kind: p.Kind, Name: p.Name, Digest: p.Digest,
						Reason: "the sha256:external sentinel is reserved for tool referrals",
					})
				return false
			}
			continue
		}
		if !digestShape.MatchString(p.Digest) {
			writePieceProblem(w, r, "studio-pin-invalid", http.StatusUnprocessableEntity,
				"publish re-validation failed", namedPiece{
					Kind: p.Kind, Name: p.Name, Digest: p.Digest,
					Reason: "referral does not pin a sha256:[a-f0-9]{64} digest",
				})
			return false
		}
	}
	return true
}
