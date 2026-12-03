// The publish state machine: re-validate pins, ask the policy layer per
// piece, then either commit (201), park pending (202), or refuse with
// the offending piece named (409). Studio forwards; Core mediates; Gate
// rules apply unchanged — no bypass exists on this surface.
package composition

import (
	"encoding/json"
	"net/http"

	"github.com/weftplane/weftplane-studio/internal/store"
)

type publishRequest struct {
	RevisionHash *string `json:"revisionHash"`
}

type publishOutcomeJSON struct {
	Outcome  string `json:"outcome"`
	Revision int    `json:"revision"`
}

type publishPendingJSON struct {
	Status string `json:"status"`
}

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
	rev, err := h.deps.Backend.GetRevisionByHash(r.Context(), ws, draftID, *req.RevisionHash)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if !h.revalidatePins(w, r, rev.Body) {
		return
	}

	pieces, err := piecesOfBody(rev.Body)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	verdict := PolicyClear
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

	row, err := h.deps.Backend.ApplyPublish(r.Context(), store.PublishParams{
		WorkspaceID: ws, DraftID: draftID, RevisionHash: *req.RevisionHash,
		Revision: rev.Revision, Verdict: string(verdict), At: h.nowUTC(),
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
	body, _ := json.Marshal(publishOutcomeJSON{Outcome: "published", Revision: row.Revision})
	h.recordIdempotency(r, scopePublish+":"+ws+":"+draftID+":"+createdBy, raw, http.StatusCreated, body)
	writeJSON(w, http.StatusCreated, json.RawMessage(body))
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
