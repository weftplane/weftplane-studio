// Package evalsets implements the C13 eval-set surface: set creation,
// frozen-version publishing, and version fetch, with the data-class
// handling and redaction-at-rest rules of design-studio §4. Case bodies
// are stored redacted (§4.7): inputs[].content, expected.referenceAnswer,
// the llm-judge rubric, context.notes, context.mcpFixtures, and tags all
// pass through the Lens ruleset before the insert. Semantic grader
// config (expected values, patterns, schemas, numeric values, tool
// sequences) and identity fields (name, caseId) are intentionally not
// scrubbed, so the metadata.redactionRuleset stamp truthfully describes
// exactly the covered set. A body naming a ruleset this build does not
// carry is refused rather than persisted under a false stamp.
package evalsets

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/weftplane/weftplane-studio/internal/authz"
	"github.com/weftplane/weftplane-studio/internal/grading"
	"github.com/weftplane/weftplane-studio/internal/httpx"
	"github.com/weftplane/weftplane-studio/internal/redaction"
	"github.com/weftplane/weftplane-studio/internal/store"
)

// MaxInlineBytes bounds the stored version body (cases inline). The
// request body is capped at the same bound, so the stored jsonb cannot
// exceed it.
const MaxInlineBytes = 2 << 20

// GraderConfig is a grader id with its configuration (openapi
// GraderConfig); config keys are grader-defined (grading package).
type GraderConfig struct {
	ID     string         `json:"id"`
	Config map[string]any `json:"config,omitempty"`
}

// CaseInput is one conversation input of a case; role and content are
// required (pointers distinguish an absent key from an empty value).
type CaseInput struct {
	Role    *string `json:"role"`
	Content *string `json:"content"`
}

// Assertion is one per-case grader expectation.
type Assertion struct {
	GraderID string         `json:"graderId"`
	Config   map[string]any `json:"config,omitempty"`
}

// Expected is the case's expected block.
type Expected struct {
	ReferenceAnswer string      `json:"referenceAnswer,omitempty"`
	Assertions      []Assertion `json:"assertions,omitempty"`
}

// Context carries the case's fixture references and authoring notes.
type Context struct {
	MCPFixtures []string `json:"mcpFixtures,omitempty"`
	Notes       string   `json:"notes,omitempty"`
}

// EvalCase is one eval-set case (openapi EvalCase).
type EvalCase struct {
	CaseID    *string     `json:"caseId"`
	DataClass string      `json:"dataClass"`
	Inputs    []CaseInput `json:"inputs"`
	Context   *Context    `json:"context,omitempty"`
	Expected  *Expected   `json:"expected,omitempty"`
	Tags      []string    `json:"tags,omitempty"`
}

// Metadata carries authoring metadata; RedactionRuleset is the ruleset
// the stored bodies were scrubbed under (stamped on persist).
type Metadata struct {
	CreatedBy        string `json:"createdBy,omitempty"`
	RedactionRuleset int    `json:"redactionRuleset,omitempty"`
}

// EvalSetInput is the create/publish body (openapi EvalSetInput).
type EvalSetInput struct {
	Name     string         `json:"name"`
	Graders  []GraderConfig `json:"graders,omitempty"`
	Cases    []EvalCase     `json:"cases"`
	Metadata *Metadata      `json:"metadata,omitempty"`
}

// fieldError is one field-level validation entry; Pointer is a JSON
// pointer into the request body.
type fieldError struct {
	Pointer string `json:"pointer"`
	Message string `json:"message"`
}

// Deps carries the wired collaborators. Now is injectable for tests.
type Deps struct {
	Store   *store.Store
	Auth    *authz.Authorizer
	Ruleset int
	Now     func() time.Time
}

// Register mounts the eval-set surface on mux. The API lane wires it
// alongside the other module registers.
func Register(mux *http.ServeMux, d Deps) {
	mux.Handle("POST /v1/workspaces/{workspaceId}/eval-sets", d.Auth.Require(authz.CapEvalSetsWrite, d.createEvalSet))
	mux.Handle("GET /v1/workspaces/{workspaceId}/eval-sets", d.Auth.Require(authz.CapEvalSetsRead, d.listEvalSets))
	mux.Handle("POST /v1/workspaces/{workspaceId}/eval-sets/{setId}/versions", d.Auth.Require(authz.CapEvalSetsWrite, d.createVersion))
	mux.Handle("GET /v1/workspaces/{workspaceId}/eval-sets/{setId}/versions/{version}", d.Auth.Require(authz.CapEvalSetsRead, d.getVersion))
}

// createEvalSet creates a set and its initial draft version; the stored
// body is the redacted input.
func (d Deps) createEvalSet(w http.ResponseWriter, r *http.Request) {
	if !pathUUIDs(w, r, "workspaceId") {
		return
	}
	in, ok := d.decodeBody(w, r)
	if !ok {
		return
	}
	p, ok := authz.PrincipalOf(r)
	if !ok {
		writeProblem(w, r, "unauthenticated", "Authentication required", http.StatusUnauthorized)
		return
	}
	body, err := json.Marshal(in)
	if err != nil {
		writeProblem(w, r, "internal", "Encoding failed", http.StatusInternalServerError)
		return
	}
	v, err := d.Store.CreateEvalSet(r.Context(), r.PathValue("workspaceId"), in.Name, p.ActorID, body)
	if err != nil {
		d.writeStoreError(w, r, err)
		return
	}
	writeVersion(w, http.StatusCreated, v, in)
}

// createVersion freezes a new published version; published versions are
// immutable and runs cite set@version.
func (d Deps) createVersion(w http.ResponseWriter, r *http.Request) {
	if !pathUUIDs(w, r, "workspaceId", "setId") {
		return
	}
	in, ok := d.decodeBody(w, r)
	if !ok {
		return
	}
	p, ok := authz.PrincipalOf(r)
	if !ok {
		writeProblem(w, r, "unauthenticated", "Authentication required", http.StatusUnauthorized)
		return
	}
	body, err := json.Marshal(in)
	if err != nil {
		writeProblem(w, r, "internal", "Encoding failed", http.StatusInternalServerError)
		return
	}
	v, err := d.Store.PublishEvalSetVersion(r.Context(), r.PathValue("workspaceId"), r.PathValue("setId"), p.ActorID, body)
	if err != nil {
		d.writeStoreError(w, r, err)
		return
	}
	writeVersion(w, http.StatusCreated, v, in)
}

// getVersion fetches one frozen (or draft) version body.
func (d Deps) getVersion(w http.ResponseWriter, r *http.Request) {
	if !pathUUIDs(w, r, "workspaceId", "setId") {
		return
	}
	version, ok := pathInt(w, r, "version", "version must be a positive integer")
	if !ok {
		return
	}
	v, err := d.Store.EvalSetVersion(r.Context(), r.PathValue("workspaceId"), r.PathValue("setId"), version)
	if err != nil {
		d.writeStoreError(w, r, err)
		return
	}
	var in EvalSetInput
	if len(v.Body) > 0 {
		if err := json.Unmarshal(v.Body, &in); err != nil {
			writeProblem(w, r, "internal", "Stored body undecodable", http.StatusInternalServerError)
			return
		}
	}
	writeVersion(w, http.StatusOK, v, &in)
}

// listEvalSets pages the workspace's sets.
func (d Deps) listEvalSets(w http.ResponseWriter, r *http.Request) {
	if !pathUUIDs(w, r, "workspaceId") {
		return
	}
	limit, ok := queryLimit(w, r)
	if !ok {
		return
	}
	rows, next, err := d.Store.ListEvalSets(r.Context(), r.PathValue("workspaceId"), r.URL.Query().Get("cursor"), limit)
	if err != nil {
		d.writeStoreError(w, r, err)
		return
	}
	items := make([]evalSetResponse, 0, len(rows))
	for _, row := range rows {
		items = append(items, evalSetResponseOf(row))
	}
	if next != "" {
		w.Header().Set("X-Next-Cursor", next)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// evalSetResponse is the openapi EvalSet shape; graders ride the latest
// version body.
type evalSetResponse struct {
	ID            string         `json:"id"`
	WorkspaceID   string         `json:"workspace_id"`
	Name          string         `json:"name"`
	LatestVersion int            `json:"latest_version"`
	Status        string         `json:"status"`
	Graders       []GraderConfig `json:"graders,omitempty"`
	CreatedBy     string         `json:"created_by,omitempty"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`
}

func evalSetResponseOf(row store.EvalSetRow) evalSetResponse {
	resp := evalSetResponse{
		ID:            row.ID,
		WorkspaceID:   row.WorkspaceID,
		Name:          row.Name,
		LatestVersion: row.LatestVersion,
		Status:        row.Status,
		CreatedBy:     row.CreatedBy,
		CreatedAt:     row.CreatedAt,
		UpdatedAt:     row.UpdatedAt,
	}
	if len(row.LatestBody) > 0 {
		var in EvalSetInput
		if json.Unmarshal(row.LatestBody, &in) == nil {
			resp.Graders = in.Graders
		}
	}
	return resp
}

// versionResponse is the openapi EvalSetVersion shape; cases are the
// stored (redacted) bodies.
type versionResponse struct {
	SetID       string         `json:"setId"`
	Version     int            `json:"version"`
	Status      string         `json:"status"`
	Graders     []GraderConfig `json:"graders,omitempty"`
	Cases       []EvalCase     `json:"cases"`
	Metadata    *Metadata      `json:"metadata,omitempty"`
	PublishedAt *time.Time     `json:"published_at"`
}

func writeVersion(w http.ResponseWriter, status int, v store.EvalSetVersionRow, in *EvalSetInput) {
	writeJSON(w, status, versionResponse{
		SetID:       v.SetID,
		Version:     v.Version,
		Status:      v.Status,
		Graders:     in.Graders,
		Cases:       in.Cases,
		Metadata:    in.Metadata,
		PublishedAt: v.PublishedAt,
	})
}

// decodeBody bounds, decodes, validates, and redacts the request body —
// in that order, so an invalid or unredactable body never reaches the
// store.
func (d Deps) decodeBody(w http.ResponseWriter, r *http.Request) (*EvalSetInput, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxInlineBytes))
	if err != nil {
		writeProblem(w, r, "invalid-input", "Invalid eval set body", http.StatusBadRequest)
		return nil, false
	}
	var in EvalSetInput
	if err := json.Unmarshal(raw, &in); err != nil {
		writeProblem(w, r, "invalid-input", "Invalid eval set body: not valid JSON", http.StatusBadRequest)
		return nil, false
	}
	if errs := validate(&in); len(errs) > 0 {
		httpx.WriteProblem(w, r, httpx.Problem{Type: "invalid-input", Title: "Eval set validation failed",
			Status: http.StatusBadRequest, Details: errs})
		return nil, false
	}
	ruleset := d.Ruleset
	if in.Metadata != nil && in.Metadata.RedactionRuleset != 0 {
		ruleset = in.Metadata.RedactionRuleset
	}
	if err := redactBody(ruleset, &in); err != nil {
		httpx.WriteProblem(w, r, httpx.Problem{Type: "invalid-input", Title: "Eval set body refused",
			Status: http.StatusBadRequest, Detail: err.Error()})
		return nil, false
	}
	if ruleset > 0 {
		if in.Metadata == nil {
			in.Metadata = &Metadata{}
		}
		in.Metadata.RedactionRuleset = ruleset
	}
	return &in, true
}

// redactBody scrubs the case free-text fields in place (§4.7: fixtures
// are stored redacted-at-rest). Covered set: inputs[].content,
// expected.referenceAnswer, the llm-judge rubric (it is handed to the
// external judge via the gateway client, so it is an egress surface and
// not just at-rest text), context.notes, context.mcpFixtures, and tags.
// Semantic grader config and identity fields are intentionally left
// verbatim — see the package doc for the truthful-stamp invariant. A
// refusal fails the request, never a partial persist.
func redactBody(ruleset int, in *EvalSetInput) error {
	for i := range in.Cases {
		c := &in.Cases[i]
		pass := func(s string) (string, error) {
			out, _, _, err := redaction.Entry(ruleset, c.DataClass, s, 0)
			return out, err
		}
		for j := range c.Inputs {
			if c.Inputs[j].Content == nil {
				continue
			}
			out, err := pass(*c.Inputs[j].Content)
			if err != nil {
				return err
			}
			c.Inputs[j].Content = &out
		}
		if c.Expected != nil {
			if c.Expected.ReferenceAnswer != "" {
				out, err := pass(c.Expected.ReferenceAnswer)
				if err != nil {
					return err
				}
				c.Expected.ReferenceAnswer = out
			}
			for ai := range c.Expected.Assertions {
				a := &c.Expected.Assertions[ai]
				if a.GraderID != grading.LLMJudge {
					continue
				}
				rubric, ok := a.Config["rubric"].(string)
				if !ok || rubric == "" {
					continue
				}
				out, err := pass(rubric)
				if err != nil {
					return err
				}
				a.Config["rubric"] = out
			}
		}
		if c.Context != nil {
			if c.Context.Notes != "" {
				out, err := pass(c.Context.Notes)
				if err != nil {
					return err
				}
				c.Context.Notes = out
			}
			for fi := range c.Context.MCPFixtures {
				out, err := pass(c.Context.MCPFixtures[fi])
				if err != nil {
					return err
				}
				c.Context.MCPFixtures[fi] = out
			}
		}
		for ti := range c.Tags {
			out, err := pass(c.Tags[ti])
			if err != nil {
				return err
			}
			c.Tags[ti] = out
		}
	}
	return nil
}

// validate enforces the §4.1 shape: required fields, the data-class
// enum, grader ids within the alpha built-in set, and unique case ids.
func validate(in *EvalSetInput) []fieldError {
	var errs []fieldError
	if in.Name == "" {
		errs = append(errs, fieldError{Pointer: "/name", Message: "name is required"})
	}
	for gi, g := range in.Graders {
		if !grading.IsBuiltIn(g.ID) {
			errs = append(errs, fieldError{Pointer: indexPtr("/graders", gi, "id"),
				Message: "unknown grader: " + g.ID})
		}
	}
	seen := map[string]bool{}
	for ci := range in.Cases {
		c := &in.Cases[ci]
		switch {
		case c.CaseID == nil || *c.CaseID == "":
			errs = append(errs, fieldError{Pointer: indexPtr("/cases", ci, "caseId"), Message: "caseId is required"})
		case seen[*c.CaseID]:
			errs = append(errs, fieldError{Pointer: indexPtr("/cases", ci, "caseId"),
				Message: "duplicate caseId: " + *c.CaseID})
		default:
			seen[*c.CaseID] = true
		}
		switch c.DataClass {
		case redaction.DataClassPublic, redaction.DataClassInternal, redaction.DataClassSensitive:
		default:
			errs = append(errs, fieldError{Pointer: indexPtr("/cases", ci, "dataClass"),
				Message: "dataClass must be one of public, internal, sensitive"})
		}
		if c.Inputs == nil {
			errs = append(errs, fieldError{Pointer: indexPtr("/cases", ci, "inputs"), Message: "inputs is required"})
		}
		for ii := range c.Inputs {
			if c.Inputs[ii].Role == nil {
				errs = append(errs, fieldError{Pointer: indexPtr(indexPtr("/cases", ci, "inputs"), ii, "role"),
					Message: "role is required"})
			}
			if c.Inputs[ii].Content == nil {
				errs = append(errs, fieldError{Pointer: indexPtr(indexPtr("/cases", ci, "inputs"), ii, "content"),
					Message: "content is required"})
			}
		}
		if c.Expected != nil {
			for ai := range c.Expected.Assertions {
				if !grading.IsBuiltIn(c.Expected.Assertions[ai].GraderID) {
					errs = append(errs, fieldError{Pointer: indexPtr(indexPtr("/cases", ci, "expected", "assertions"), ai, "graderId"),
						Message: "unknown grader: " + c.Expected.Assertions[ai].GraderID})
				}
			}
		}
	}
	if in.Metadata != nil && in.Metadata.RedactionRuleset != 0 && !redaction.Carried(in.Metadata.RedactionRuleset) {
		errs = append(errs, fieldError{Pointer: "/metadata/redactionRuleset",
			Message: "redaction ruleset is not carried by this deployment"})
	}
	return errs
}

// indexPtr appends an index segment and optional leaf segments to a
// JSON pointer base.
func indexPtr(base string, idx int, leaf ...string) string {
	out := base + "/" + strconv.Itoa(idx)
	for _, l := range leaf {
		out += "/" + l
	}
	return out
}

// writeStoreError maps store errors onto the convention set; anything
// unrecognized is an internal problem, never a leaked driver message.
func (d Deps) writeStoreError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrEvalSetNotFound):
		writeProblem(w, r, "not-found", "Not found", http.StatusNotFound)
	case errors.Is(err, store.ErrEvalSetImmutable):
		httpx.WriteProblem(w, r, httpx.Problem{Type: "studio-eval-set-immutable", Title: "Eval-set version is immutable",
			Status: http.StatusConflict,
			Detail: "published versions are immutable; runs cite set@version"})
	case errors.Is(err, store.ErrEvalSetConflict):
		writeProblem(w, r, "conflict", "Conflict", http.StatusConflict)
	default:
		writeProblem(w, r, "internal", "Storage failure", http.StatusInternalServerError)
	}
}

func writeProblem(w http.ResponseWriter, r *http.Request, typ, title string, status int) {
	httpx.WriteProblem(w, r, httpx.Problem{Type: typ, Title: title, Status: status})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// pathUUIDs validates every named path segment as a UUID shape so the
// queries' uuid casts can never fail; malformed values are a 400.
func pathUUIDs(w http.ResponseWriter, r *http.Request, names ...string) bool {
	for _, n := range names {
		if !uuidShape(r.PathValue(n)) {
			writeProblem(w, r, "invalid-input", n+" must be a UUID", http.StatusBadRequest)
			return false
		}
	}
	return true
}

// pathInt parses an integer path segment, answering 400 otherwise.
func pathInt(w http.ResponseWriter, r *http.Request, name, detail string) (int, bool) {
	v, err := strconv.Atoi(r.PathValue(name))
	if err != nil || v <= 0 {
		writeProblem(w, r, "invalid-input", detail, http.StatusBadRequest)
		return 0, false
	}
	return v, true
}

// queryLimit parses ?limit= (default 50, max 500, the C13 convention).
func queryLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	v := r.URL.Query().Get("limit")
	if v == "" {
		return 50, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 500 {
		writeProblem(w, r, "invalid-input", "limit must be between 1 and 500", http.StatusBadRequest)
		return 0, false
	}
	return n, true
}

// uuidShape reports the canonical 8-4-4-4-12 hex form.
func uuidShape(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !isHex(c) {
				return false
			}
		}
	}
	return true
}

func isHex(c rune) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}
