package executor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weftplane/weftplane-studio/internal/evalsets"
	"github.com/weftplane/weftplane-studio/internal/gateway"
	"github.com/weftplane/weftplane-studio/internal/grading"
	"github.com/weftplane/weftplane-studio/internal/runs"
	"github.com/weftplane/weftplane-studio/internal/store"
)

// ---- ids ----

const (
	testWorkspace = "11111111-1111-4111-8111-111111111111"
	testRun       = "0f0e0d0c-0b0a-4000-8000-000000000001"
	testSetID     = "22222222-2222-4222-8222-222222222222"
)

func strPtr(s string) *string { return &s }

// ---- fake backend ----

type fakeBackend struct {
	mu        sync.Mutex
	rows      map[string]store.RunRow
	results   []store.RunResultRow
	cases     []store.CaseRecordParams
	events    []eventRecord
	versions  map[string]store.EvalSetVersionRow
	revisions map[string][]byte
	history   [][2]string // transition pairs in order
}

type eventRecord struct {
	kind    string
	payload map[string]any
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{
		rows:      map[string]store.RunRow{},
		versions:  map[string]store.EvalSetVersionRow{},
		revisions: map[string][]byte{},
	}
}

func (f *fakeBackend) putRow(row store.RunRow) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows[row.ID] = row
}

func (f *fakeBackend) setStatus(status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	row := f.rows[testRun]
	row.Status = status
	f.rows[testRun] = row
}

func (f *fakeBackend) getRow() store.RunRow {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rows[testRun]
}

func (f *fakeBackend) transitionHistory() [][2]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][2]string(nil), f.history...)
}

func (f *fakeBackend) recordedEvents() []eventRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]eventRecord(nil), f.events...)
}

func (f *fakeBackend) CreateRun(_ context.Context, p store.CreateRunParams) (store.RunRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	row := store.RunRow{ID: p.ID, WorkspaceID: p.WorkspaceID, Manifest: p.Manifest,
		CandidateRef: p.CandidateRef, Status: store.RunQueued, CreatedBy: p.CreatedBy}
	f.rows[p.ID] = row
	return row, nil
}

func (f *fakeBackend) GetRun(_ context.Context, workspaceID, runID string) (store.RunRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	row, ok := f.rows[runID]
	if !ok || row.WorkspaceID != workspaceID {
		return store.RunRow{}, store.ErrRunNotFound
	}
	return row, nil
}

func (f *fakeBackend) ListRuns(context.Context, string, string, int) ([]store.RunRow, string, error) {
	return nil, "", nil
}

func (f *fakeBackend) CountActiveRuns(context.Context, string) (int, error) { return 0, nil }

func (f *fakeBackend) TransitionRun(_ context.Context, p store.TransitionRunParams) (store.RunRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	row, ok := f.rows[p.RunID]
	if !ok || row.WorkspaceID != p.WorkspaceID {
		return store.RunRow{}, store.ErrRunNotFound
	}
	if row.Status != p.From || !store.CanTransitionRun(p.From, p.To) {
		return store.RunRow{}, store.ErrRunState
	}
	// Mirror the real store's modifier gate: a non-"none" modifier is only
	// legal into failed. An empty modifier is a caller bug (the driver
	// normalizes "" to "none" before the CAS) — refuse it like the real
	// store refuses an unclassified modifier.
	if p.FailureModifier != store.FailureModifierNone {
		if p.To != store.RunFailed {
			return store.RunRow{}, store.ErrRunState
		}
	}
	row.Status = p.To
	if p.To == store.RunFailed {
		row.FailureModifier = p.FailureModifier
	}
	now := time.Now()
	if row.StartedAt == nil {
		row.StartedAt = &now
	}
	if store.RunIsTerminal(p.To) {
		row.EndedAt = &now
	}
	f.rows[p.RunID] = row
	f.history = append(f.history, [2]string{p.From, p.To})
	return row, nil
}

func (f *fakeBackend) ListRunResults(context.Context, string, string, int) ([]store.RunResultRow, string, error) {
	return nil, "", nil
}

func (f *fakeBackend) AllRunResults(_ context.Context, runID string) ([]store.RunResultRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []store.RunResultRow
	for _, r := range f.results {
		if r.RunID == runID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeBackend) RunTranscript(context.Context, string, string, string) ([]store.TranscriptRow, error) {
	return nil, nil
}

func (f *fakeBackend) RecordCase(_ context.Context, p store.CaseRecordParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cases = append(f.cases, p)
	for _, r := range p.Results {
		f.results = append(f.results, store.RunResultRow{
			ID: fmt.Sprintf("res-%d", len(f.results)), RunID: p.RunID,
			CaseID: r.CaseID, GraderID: r.GraderID, Attempt: r.Attempt,
			Score: r.Score, Passed: r.Passed, Reason: r.Reason,
		})
	}
	return nil
}

func (f *fakeBackend) EvalSetVersion(_ context.Context, _, setID string, version int) (store.EvalSetVersionRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.versions[setID+"@"+strconv.Itoa(version)]
	if !ok {
		return store.EvalSetVersionRow{}, store.ErrEvalSetNotFound
	}
	return v, nil
}

func (f *fakeBackend) putVersion(setID string, version int, status string, body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.versions[setID+"@"+strconv.Itoa(version)] = store.EvalSetVersionRow{SetID: setID, Version: version, Status: status, Body: body}
}

func (f *fakeBackend) IdemGet(context.Context, string, string) (*store.IdemRecord, error) {
	return nil, nil
}

func (f *fakeBackend) IdemPut(context.Context, string, string, string, int, []byte) error {
	return nil
}

func (f *fakeBackend) SetRunSandboxRef(_ context.Context, workspaceID, runID, ref string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	row, ok := f.rows[runID]
	if !ok || row.WorkspaceID != workspaceID || store.RunIsTerminal(row.Status) {
		return store.ErrRunState
	}
	row.SandboxRef = &ref
	f.rows[runID] = row
	return nil
}

func (f *fakeBackend) SetRunIncomplete(_ context.Context, workspaceID, runID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	row, ok := f.rows[runID]
	if !ok || row.WorkspaceID != workspaceID || store.RunIsTerminal(row.Status) {
		return store.ErrRunState
	}
	row.Incomplete = true
	f.rows[runID] = row
	return nil
}

func (f *fakeBackend) RevisionBodyByHash(_ context.Context, _, hash string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, ok := f.revisions[hash]
	if !ok {
		return nil, store.ErrRevisionNotFound
	}
	return body, nil
}

func (f *fakeBackend) putRevision(hash string, body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revisions[hash] = body
}

func (f *fakeBackend) ListLiveRuns(_ context.Context, limit int) ([]store.RunRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []store.RunRow
	for _, row := range f.rows {
		if !store.RunIsTerminal(row.Status) {
			out = append(out, row)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (f *fakeBackend) RecordEvent(_ context.Context, _, _, kind string, payload map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, eventRecord{kind: kind, payload: payload})
	return nil
}

// ---- fake core ----

type fakeCore struct {
	mu          sync.Mutex
	defs        map[string][]byte
	submits     int
	last        *SubmitRequest
	submitErr   error
	submitErrFn func(n int) error
	onSubmit    func(n int)
	polls       int
	condErr     error
	condErrFn   func(n int) error
	conds       []Conditions
	teardowns   int
}

func newFakeCore() *fakeCore { return &fakeCore{defs: map[string][]byte{}} }

func (f *fakeCore) SubmitSandboxRun(_ context.Context, _ string, req SubmitRequest) error {
	f.mu.Lock()
	f.submits++
	r := req
	f.last = &r
	n := f.submits
	cb, err := f.onSubmit, f.submitErr
	fn := f.submitErrFn
	f.mu.Unlock()
	if cb != nil {
		cb(n)
	}
	if fn != nil {
		return fn(n)
	}
	return err
}

func (f *fakeCore) lastSubmit() *SubmitRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last
}

func (f *fakeCore) SandboxRunConditions(_ context.Context, _, _ string) (Conditions, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.polls++
	if f.condErrFn != nil {
		if err := f.condErrFn(f.polls); err != nil {
			return Conditions{}, err
		}
	}
	if f.condErr != nil {
		return Conditions{}, f.condErr
	}
	if len(f.conds) == 0 {
		return Conditions{}, nil
	}
	c := f.conds[0]
	if len(f.conds) > 1 {
		f.conds = f.conds[1:]
	}
	return c, nil
}

func (f *fakeCore) RequestTeardown(context.Context, string, string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.teardowns++
	return nil
}

func (f *fakeCore) DefinitionByDigest(_ context.Context, _, digest string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, ok := f.defs[digest]
	if !ok {
		return nil, fmt.Errorf("no definition for %s", digest)
	}
	return body, nil
}

func (f *fakeCore) submitCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.submits
}

func (f *fakeCore) teardownCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.teardowns
}

// ---- fake eval ----

type fakeEval struct {
	mu    sync.Mutex
	resps map[string]EvalResult
	errs  map[string]error
	calls []string
	block chan struct{}
}

func newFakeEval() *fakeEval {
	return &fakeEval{resps: map[string]EvalResult{}, errs: map[string]error{}}
}

func (f *fakeEval) Execute(ctx context.Context, req EvalRequest) (EvalResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, fmt.Sprintf("%s|%d", req.CaseID, req.Attempt))
	block := f.block
	resp := f.resps[req.CaseID]
	err, hasErr := f.errs[req.CaseID]
	f.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return EvalResult{}, ctx.Err()
		}
	}
	if hasErr {
		return EvalResult{}, err
	}
	return resp, nil
}

func (f *fakeEval) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// ---- gateway stub server ----

// exchangeCounts tallies lease exchanges by grant set.
type exchangeCounts struct {
	mu        sync.Mutex
	modelMCP  int // [wp:sbx:…] — the run lease
	modelOnly int // [wp:studio:…] — the judge lease
	other     int
	inferHits int
	lastAuth  string
}

func (c *exchangeCounts) totals() (mcp, model, other, infers int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.modelMCP, c.modelOnly, c.other, c.inferHits
}

// newGatewayServer serves the C8 exchange and infer endpoints for the
// real client; exchanges are counted by grant set so the exactly-two
// invariant is observed at the wire.
func newGatewayServer(t *testing.T, counts *exchangeCounts, inferReply string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/token/exchange", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Credential string   `json:"credential"`
			Audiences  []string `json:"audiences"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		counts.mu.Lock()
		runLease, judgeLease := false, false
		for _, a := range body.Audiences {
			switch {
			case strings.HasPrefix(a, "wp:sbx:"):
				runLease = true
			case strings.HasPrefix(a, "wp:studio:"):
				judgeLease = true
			}
		}
		switch {
		case runLease:
			counts.modelMCP++
		case judgeLease:
			counts.modelOnly++
		default:
			counts.other++
		}
		counts.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token":     "lease-token",
			"expiresAt": time.Now().Add(15 * time.Minute).Format(time.RFC3339Nano),
			"audiences": body.Audiences,
		})
	})
	mux.HandleFunc("POST /v1/budgets/register", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"runId":         "r",
			"tokenCap":      200000,
			"costCapMicros": 5000000,
		})
	})
	mux.HandleFunc("POST /v1/infer", func(w http.ResponseWriter, r *http.Request) {
		counts.mu.Lock()
		counts.inferHits++
		counts.lastAuth = r.Header.Get("Authorization")
		counts.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content": []map[string]string{{"type": "text", "text": inferReply}},
			"usage":   map[string]int64{"input_tokens": 10, "output_tokens": 5},
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func newGatewayClient(t *testing.T, baseURL string) *gateway.Client {
	t.Helper()
	c, err := gateway.New(gateway.Config{
		BaseURL:    baseURL,
		Credential: "test-sa-credential",
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// ---- builders ----

func digestOf(def []byte) string {
	sum := sha256.Sum256(def)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func testDefinition() []byte { return []byte(`{"schemaVersion":1,"name":"t"}`) }

func evalSetBody(t *testing.T, cases []evalsets.EvalCase) []byte {
	t.Helper()
	body, err := json.Marshal(evalsets.EvalSetInput{Name: "set", Cases: cases})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func simpleCase(id, content string) evalsets.EvalCase {
	return evalsets.EvalCase{
		CaseID:    &id,
		DataClass: "public",
		Inputs:    []evalsets.CaseInput{{Role: strPtr("user"), Content: &content}},
		Expected: &evalsets.Expected{Assertions: []evalsets.Assertion{{
			GraderID: "exact-match", Config: map[string]any{"expected": "alpha"},
		}}},
	}
}

func manifestBytes(t *testing.T, def []byte, graders []string, mutate func(*runs.RunManifest)) []byte {
	t.Helper()
	m := &runs.RunManifest{
		Candidate: runs.CandidateRef{DraftRevision: digestOf(def)},
		EvalSet:   runs.EvalSetRef{ID: testSetID, Version: 1},
		Graders:   graders,
		Execution: &runs.ExecutionBlock{Concurrency: 1},
		Redaction: &runs.RedactionBlock{Ruleset: 1},
	}
	if mutate != nil {
		mutate(m)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func testRow(t *testing.T, def []byte, graders []string, status string) store.RunRow {
	return store.RunRow{
		ID:           testRun,
		WorkspaceID:  testWorkspace,
		Manifest:     manifestBytes(t, def, graders, nil),
		CandidateRef: digestOf(def),
		Status:       status,
	}
}

func newTestLoop(t *testing.T, b *fakeBackend, core *fakeCore, ev EvalClient, gw *gateway.Client, judge grading.JudgeClient, tune func(*LoopDeps)) *Loop {
	t.Helper()
	if gw == nil {
		gw = newGatewayClient(t, newGatewayServer(t, &exchangeCounts{}, "").URL)
	}
	deps := LoopDeps{
		Backend:          b,
		Core:             core,
		Eval:             ev,
		Gateway:          gw,
		Judge:            judge,
		PollInterval:     time.Millisecond,
		ProvisionTimeout: 2 * time.Second,
	}
	if judge == nil {
		deps.Judge = gw // production wiring: the gateway client is the judge
	}
	if tune != nil {
		tune(&deps)
	}
	l, err := New(deps)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// startRow puts a run row in `status` with a published version backing
// the manifest's citation and the candidate definition resolvable.
func startRow(b *fakeBackend, t *testing.T, def []byte, graders []string, status string, cases []evalsets.EvalCase) {
	b.putRow(testRow(t, def, graders, status))
	b.putVersion(testSetID, 1, "published", evalSetBody(t, cases))
	b.putRevision(digestOf(def), def)
}
