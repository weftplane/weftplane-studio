// Run route implementations. Submit validates the manifest totally
// before any state exists; every other route is a read or a guarded
// state move over workspace-scoped rows.
package runs

import (
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/weftplane/weftplane-studio/internal/store"
)

// submit validates and stores a run manifest. 202 with the allocated
// runId; 422 with field-level details; 429 when the workspace's
// concurrent-sandbox cap is reached. The manifest is stored verbatim
// while the applied (clamped) budget rides the run row.
func (h *handlers) submit(w http.ResponseWriter, r *http.Request) {
	if !pathUUIDs(w, r, "workspaceId") {
		return
	}
	actorID, ok := h.principalID(w, r)
	if !ok {
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeProblem(w, r, "invalid-input", problemTitles["invalid-input"], http.StatusBadRequest,
			"manifest body could not be read", nil)
		return
	}
	if h.replay(w, r, scopeSubmit, raw) {
		return
	}
	workspaceID := r.PathValue("workspaceId")

	m, errs := parseManifest(raw)
	errs = append(errs, func() []fieldError {
		if m == nil {
			return nil
		}
		return validateManifestRules(m)
	}()...)
	if m != nil && len(errs) == 0 {
		errs = append(errs, h.checkEvalSetCitation(r, workspaceID, m)...)
	}
	if len(errs) > 0 {
		writeProblem(w, r, "studio-manifest-invalid", problemTitles["studio-manifest-invalid"],
			http.StatusUnprocessableEntity, "manifest validation failed", errs)
		return
	}

	// The concurrent-sandbox cap counts runs holding a sandbox;
	// queued runs wait and consume no slot.
	if n, err := h.deps.Backend.CountActiveRuns(r.Context(), workspaceID); err == nil &&
		n >= h.deps.WorkspaceSandboxLimit {
		writeProblem(w, r, "studio-run-limit", problemTitles["studio-run-limit"],
			http.StatusTooManyRequests, "workspace concurrent-sandbox cap reached", nil)
		return
	}

	applied, err := json.Marshal(clampBudget(m, h.deps.Limits))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	candidate := m.Candidate.Ref()
	var baseline *string
	if m.Baseline != nil {
		ref := m.Baseline.Ref()
		baseline = &ref
	}
	row, err := h.deps.Backend.CreateRun(r.Context(), store.CreateRunParams{
		ID:             store.UUIDv7(),
		WorkspaceID:    workspaceID,
		Manifest:       raw,
		CandidateRef:   candidate,
		BaselineRef:    baseline,
		AppliedBudget:  applied,
		IdempotencyKey: optionalKey(r),
		CreatedBy:      actorID,
		CreatedAt:      h.deps.Now(),
	})
	if err != nil {
		h.fail(w, r, err)
		return
	}

	body, err := json.Marshal(runAccepted{RunID: row.ID, Status: "queued"})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.record(w, r, scopeSubmit, bodyFingerprint(raw), http.StatusAccepted, body)
	writeJSON(w, http.StatusAccepted, json.RawMessage(body))
}

func optionalKey(r *http.Request) *string {
	if key := r.Header.Get("Idempotency-Key"); key != "" {
		return &key
	}
	return nil
}

// checkEvalSetCitation resolves the cited eval-set version: it must
// exist, be published (a mutable citation would falsify results), and —
// when it carries sensitive cases — be acknowledged by the manifest.
func (h *handlers) checkEvalSetCitation(r *http.Request, workspaceID string, m *RunManifest) []fieldError {
	v, err := h.deps.Backend.EvalSetVersion(r.Context(), workspaceID, m.EvalSet.ID, m.EvalSet.Version)
	if err != nil {
		return []fieldError{{Pointer: "/evalSet", Message: "cited eval-set version does not exist in this workspace"}}
	}
	if v.Status != "published" {
		return []fieldError{{Pointer: "/evalSet", Message: "cited eval-set version is not published: runs cite frozen versions"}}
	}
	sensitive, err := hasSensitiveCase(v.Body)
	if err != nil {
		return []fieldError{{Pointer: "/evalSet", Message: "cited eval-set version body is undecodable"}}
	}
	if sensitive && !m.AckSensitiveCases {
		return []fieldError{{Pointer: "/ackSensitiveCases",
			Message: "the cited eval set carries sensitive cases; the per-run acknowledgment flag is required"}}
	}
	return nil
}

type runAccepted struct {
	RunID  string `json:"runId"`
	Status string `json:"status"`
}

// runResponse is the openapi Run shape; manifest rides verbatim.
type runResponse struct {
	ID                string             `json:"id"`
	WorkspaceID       string             `json:"workspace_id"`
	Manifest          json.RawMessage    `json:"manifest"`
	CandidateRef      string             `json:"candidate_ref"`
	BaselineRef       *string            `json:"baseline_ref"`
	Status            string             `json:"status"`
	FailureModifier   string             `json:"failure_modifier"`
	Incomplete        bool               `json:"incomplete"`
	SandboxRef        *string            `json:"sandbox_ref,omitempty"`
	SandboxConditions []sandboxCondition `json:"sandbox_conditions"`
	AppliedBudget     json.RawMessage    `json:"applied_budget,omitempty"`
	Score             *scoreResponse     `json:"score,omitempty"`
	CreatedBy         string             `json:"created_by,omitempty"`
	CreatedAt         time.Time          `json:"created_at"`
	StartedAt         *time.Time         `json:"started_at"`
	EndedAt           *time.Time         `json:"ended_at"`
}

type sandboxCondition struct {
	Type   string `json:"type"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

type scoreResponse struct {
	PassRate  float64            `json:"passRate"`
	PerGrader map[string]float64 `json:"perGrader"`
}

func runResponseOf(row store.RunRow, withScore bool) runResponse {
	resp := runResponse{
		ID: row.ID, WorkspaceID: row.WorkspaceID,
		Manifest:     json.RawMessage(row.Manifest),
		CandidateRef: row.CandidateRef, BaselineRef: row.BaselineRef,
		Status: row.Status, FailureModifier: row.FailureModifier,
		Incomplete: row.Incomplete, SandboxRef: row.SandboxRef,
		AppliedBudget: json.RawMessage(row.AppliedBudget),
		CreatedBy:     row.CreatedBy, CreatedAt: row.CreatedAt,
		StartedAt: row.StartedAt, EndedAt: row.EndedAt,
		SandboxConditions: []sandboxCondition{},
	}
	if withScore && row.Score != nil {
		resp.Score = &scoreResponse{PassRate: row.Score.PassRate, PerGrader: row.Score.PerGrader}
	}
	return resp
}

// get returns one run's status, progress, aggregate score, and any
// relayed sandbox conditions.
func (h *handlers) get(w http.ResponseWriter, r *http.Request) {
	if !pathUUIDs(w, r, "workspaceId", "runId") {
		return
	}
	row, err := h.deps.Backend.GetRun(r.Context(), r.PathValue("workspaceId"), r.PathValue("runId"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, runResponseOf(row, true))
}

// list pages the workspace's runs.
func (h *handlers) list(w http.ResponseWriter, r *http.Request) {
	if !pathUUIDs(w, r, "workspaceId") {
		return
	}
	limit, ok := queryLimit(w, r)
	if !ok {
		return
	}
	rows, next, err := h.deps.Backend.ListRuns(r.Context(), r.PathValue("workspaceId"),
		r.URL.Query().Get("cursor"), limit)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	items := make([]runResponse, 0, len(rows))
	for _, row := range rows {
		items = append(items, runResponseOf(row, false))
	}
	if next != "" {
		w.Header().Set("X-Next-Cursor", next)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// resultResponse is the openapi RunResult shape.
type resultResponse struct {
	CaseID     string          `json:"caseId"`
	GraderID   string          `json:"graderId"`
	Attempt    int             `json:"attempt,omitempty"`
	Score      float64         `json:"score"`
	Passed     bool            `json:"passed"`
	Reason     string          `json:"reason,omitempty"`
	LatencyMS  int64           `json:"latencyMs,omitempty"`
	TokenUsage json.RawMessage `json:"tokenUsage,omitempty"`
	CostMicros *int64          `json:"costMicros,omitempty"`
	RecordedAt time.Time       `json:"recordedAt"`
}

// results pages a run's per-case results (append-only during a run).
func (h *handlers) results(w http.ResponseWriter, r *http.Request) {
	if !pathUUIDs(w, r, "workspaceId", "runId") {
		return
	}
	limit, ok := queryLimit(w, r)
	if !ok {
		return
	}
	rows, next, err := h.deps.Backend.ListRunResults(r.Context(), r.PathValue("runId"),
		r.URL.Query().Get("cursor"), limit)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	items := make([]resultResponse, 0, len(rows))
	for _, row := range rows {
		items = append(items, resultResponse{
			CaseID: row.CaseID, GraderID: row.GraderID, Attempt: row.Attempt,
			Score: row.Score, Passed: row.Passed, Reason: row.Reason,
			LatencyMS: row.LatencyMS, TokenUsage: row.TokenUsage,
			CostMicros: row.CostMicros, RecordedAt: row.RecordedAt,
		})
	}
	if next != "" {
		w.Header().Set("X-Next-Cursor", next)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// transcript serves one case's redacted transcript. Only body_redacted
// exists — there is no raw column to serve, ever.
func (h *handlers) transcript(w http.ResponseWriter, r *http.Request) {
	if !pathUUIDs(w, r, "workspaceId", "runId") {
		return
	}
	caseID := r.PathValue("caseId")
	rows, err := h.deps.Backend.RunTranscript(r.Context(), r.PathValue("workspaceId"),
		r.PathValue("runId"), caseID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if len(rows) == 0 {
		writeProblem(w, r, "not-found", problemTitles["not-found"], http.StatusNotFound,
			"no stored transcript for this case: transcripts are stored only when the manifest asks, and always redacted", nil)
		return
	}
	entries := make([]transcriptEntry, 0, len(rows))
	for _, row := range rows {
		entries = append(entries, transcriptEntry{
			Seq: row.Seq, Role: row.Role, BodyRedacted: row.Body,
			CharCount: row.CharCount, Truncated: row.Truncated,
		})
	}
	writeJSON(w, http.StatusOK, transcriptResponse{
		RunID: r.PathValue("runId"), CaseID: caseID,
		RedactionRuleset: rows[0].Ruleset, Entries: entries,
	})
}

type transcriptEntry struct {
	Seq          int    `json:"seq"`
	Role         string `json:"role"`
	BodyRedacted string `json:"bodyRedacted"`
	CharCount    int    `json:"charCount"`
	Truncated    bool   `json:"truncated"`
}

type transcriptResponse struct {
	RunID            string            `json:"runId"`
	CaseID           string            `json:"caseId"`
	RedactionRuleset int               `json:"redactionRuleset"`
	Entries          []transcriptEntry `json:"entries"`
}

// compare emits the delta report against a baseline run. Modeled as
// POST because it is a computed view, keyed under Idempotency-Key.
func (h *handlers) compare(w http.ResponseWriter, r *http.Request) {
	if !pathUUIDs(w, r, "workspaceId", "runId") {
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeProblem(w, r, "invalid-input", problemTitles["invalid-input"], http.StatusBadRequest,
			"compare body could not be read", nil)
		return
	}
	if h.replay(w, r, scopeCompare, raw) {
		return
	}
	workspaceID := r.PathValue("workspaceId")
	candidateID := r.PathValue("runId")

	var req struct {
		BaselineRunID string `json:"baselineRunId"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || !uuidShape(req.BaselineRunID) {
		writeProblem(w, r, "invalid-input", problemTitles["invalid-input"], http.StatusBadRequest,
			"baselineRunId is required and must be a UUID", nil)
		return
	}

	candidate, err := h.deps.Backend.GetRun(r.Context(), workspaceID, candidateID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	baseline, err := h.deps.Backend.GetRun(r.Context(), workspaceID, req.BaselineRunID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	candRows, err := h.deps.Backend.AllRunResults(r.Context(), candidate.ID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	baseRows, err := h.deps.Backend.AllRunResults(r.Context(), baseline.ID)
	if err != nil {
		h.fail(w, r, err)
		return
	}

	report := BuildDeltaReport(candidate.ID, baseline.ID, candRows, baseRows, h.evalTags(r, workspaceID, candidate))

	body, err := json.Marshal(report)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.record(w, r, scopeCompare, bodyFingerprint(raw), http.StatusOK, body)
	writeJSON(w, http.StatusOK, json.RawMessage(body))
}

// evalTags best-effort loads the candidate's cited eval-set version for
// the per-tag counts; an unloadable body just means no tags.
func (h *handlers) evalTags(r *http.Request, workspaceID string, candidate store.RunRow) map[string][]string {
	var m RunManifest
	if json.Unmarshal(candidate.Manifest, &m) != nil || m.EvalSet.ID == "" {
		return nil
	}
	v, err := h.deps.Backend.EvalSetVersion(r.Context(), workspaceID, m.EvalSet.ID, m.EvalSet.Version)
	if err != nil {
		return nil
	}
	return caseTags(v.Body)
}

// cancel requests immediate teardown: the state moves to cancelled (a
// terminal state, immutable from there) and the lease is revoked at
// teardown. Cancel against a terminal run is a conflict.
func (h *handlers) cancel(w http.ResponseWriter, r *http.Request) {
	if !pathUUIDs(w, r, "workspaceId", "runId") {
		return
	}
	if h.replayBodyless(w, r) {
		return
	}
	workspaceID, runID := r.PathValue("workspaceId"), r.PathValue("runId")
	row, err := h.deps.Backend.GetRun(r.Context(), workspaceID, runID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	updated, err := h.deps.Backend.TransitionRun(r.Context(), store.TransitionRunParams{
		WorkspaceID: workspaceID, RunID: runID,
		From: row.Status, To: StatusCancelled, At: h.deps.Now(),
	})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	updated.Score = nil

	body, err := json.Marshal(runResponseOf(updated, false))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.record(w, r, scopeCancel, bodyFingerprint([]byte(workspaceID+"/"+runID)), http.StatusAccepted, body)
	writeJSON(w, http.StatusAccepted, json.RawMessage(body))
}

// replayBodyless handles replay for the cancel route, whose request
// carries no body: the fingerprint binds the route's resource identity.
func (h *handlers) replayBodyless(w http.ResponseWriter, r *http.Request) bool {
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		return false
	}
	raw := []byte(r.PathValue("workspaceId") + "/" + r.PathValue("runId"))
	return h.replay(w, r, scopeCancel, raw)
}
