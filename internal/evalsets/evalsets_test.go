package evalsets

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/weftplane/weftplane-studio/internal/grading"
	"github.com/weftplane/weftplane-studio/internal/redaction"
)

const testWorkspace = "01947c5a-7e89-7dd0-9f61-1f3a9c0b2d41"

func ptr(s string) *string { return &s }

func validInput() *EvalSetInput {
	return &EvalSetInput{
		Name: "rollback-drill",
		Cases: []EvalCase{{
			CaseID:    ptr("case-1"),
			DataClass: redaction.DataClassPublic,
			Inputs:    []CaseInput{{Role: ptr("user"), Content: ptr("roll back deploy-7")}},
		}},
	}
}

func TestValidate(t *testing.T) {
	t.Run("valid minimal", func(t *testing.T) {
		if errs := validate(validInput()); len(errs) != 0 {
			t.Fatalf("unexpected errors: %+v", errs)
		}
	})
	t.Run("empty cases allowed", func(t *testing.T) {
		in := validInput()
		in.Cases = nil
		if errs := validate(in); len(errs) != 0 {
			t.Fatalf("unexpected errors: %+v", errs)
		}
	})
	cases := []struct {
		name   string
		mutate func(*EvalSetInput)
		want   string
	}{
		{"missing name", func(in *EvalSetInput) { in.Name = "" }, "/name"},
		{"unknown top grader", func(in *EvalSetInput) {
			in.Graders = []GraderConfig{{ID: "semantic-similarity"}}
		}, "/graders/0/id"},
		{"nil caseId", func(in *EvalSetInput) { in.Cases[0].CaseID = nil }, "/cases/0/caseId"},
		{"empty caseId", func(in *EvalSetInput) { in.Cases[0].CaseID = ptr("") }, "/cases/0/caseId"},
		{"duplicate caseId", func(in *EvalSetInput) {
			in.Cases = append(in.Cases, in.Cases[0])
		}, "/cases/1/caseId"},
		{"bad dataClass", func(in *EvalSetInput) { in.Cases[0].DataClass = "secret" }, "/cases/0/dataClass"},
		{"nil inputs", func(in *EvalSetInput) { in.Cases[0].Inputs = nil }, "/cases/0/inputs"},
		{"nil role", func(in *EvalSetInput) { in.Cases[0].Inputs[0].Role = nil }, "/cases/0/inputs/0/role"},
		{"nil content", func(in *EvalSetInput) { in.Cases[0].Inputs[0].Content = nil }, "/cases/0/inputs/0/content"},
		{"unknown assertion grader", func(in *EvalSetInput) {
			in.Cases[0].Expected = &Expected{Assertions: []Assertion{{GraderID: "custom-wasm"}}}
		}, "/cases/0/expected/assertions/0/graderId"},
		{"uncarried ruleset", func(in *EvalSetInput) {
			in.Metadata = &Metadata{RedactionRuleset: 2}
		}, "/metadata/redactionRuleset"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := validInput()
			tc.mutate(in)
			errs := validate(in)
			if len(errs) == 0 {
				t.Fatal("expected field errors, got none")
			}
			var got []string
			for _, e := range errs {
				got = append(got, e.Pointer)
			}
			if len(got) != 1 || got[0] != tc.want {
				t.Fatalf("pointers = %v, want [%s]", got, tc.want)
			}
		})
	}
}

func TestRedactBodyScrubsAllPersistedText(t *testing.T) {
	in := validInput()
	in.Cases[0].DataClass = redaction.DataClassSensitive
	in.Cases[0].Inputs[0].Content = ptr("auth: Bearer abc123def456, then roll back")
	in.Cases[0].Expected = &Expected{
		ReferenceAnswer: "call with sk-ant-api03-xyz",
		Assertions: []Assertion{{
			GraderID: grading.LLMJudge,
			Config:   map[string]any{"rubric": "score correctness; probe api-key = 1234567890abcdef"},
		}},
	}
	in.Cases[0].Context = &Context{
		Notes:       "authorization: Basic dXNlcjpwYXNz",
		MCPFixtures: []string{"logs://deploy-7?header=Bearer abc123def456"},
	}
	in.Cases[0].Tags = []string{"prod", "tag with sk-ant-api03-xyz inside"}
	if err := redactBody(redaction.RulesetVersion, in); err != nil {
		t.Fatalf("redactBody: %v", err)
	}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	// The ruleset scrubs the header pair "authorization: Basic" but, by
	// lens parity, leaves material after a space — assert the pair, not
	// the trailing token.
	for _, secret := range []string{"abc123def456", "sk-ant-api03-xyz", "authorization: Basic", "1234567890abcdef"} {
		if strings.Contains(body, secret) {
			t.Fatalf("secret %q survived in stored body: %s", secret, body)
		}
	}
	if got := strings.Count(body, "[REDACTED]"); got != 6 {
		t.Fatalf("want six sentinels (content, reference, rubric, notes, fixture, tag), got %d: %s", got, body)
	}
}

func TestRedactBodyLeavesSemanticConfigAndIdentity(t *testing.T) {
	in := validInput()
	in.Cases[0].DataClass = redaction.DataClassSensitive
	in.Cases[0].Expected = &Expected{Assertions: []Assertion{
		{GraderID: grading.Regex, Config: map[string]any{"pattern": `x-api-key\s*[:=]\s*\S+`}},
		{GraderID: grading.ExactMatch, Config: map[string]any{"expected": "api-key = 1234567890abcdef"}},
	}}
	if err := redactBody(redaction.RulesetVersion, in); err != nil {
		t.Fatalf("redactBody: %v", err)
	}
	if got := in.Cases[0].Expected.Assertions[0].Config["pattern"]; got != `x-api-key\s*[:=]\s*\S+` {
		t.Fatalf("regex pattern must stay verbatim, got %v", got)
	}
	if got := in.Cases[0].Expected.Assertions[1].Config["expected"]; got != "api-key = 1234567890abcdef" {
		t.Fatalf("exact-match expected must stay verbatim, got %v", got)
	}
	if in.Name != "rollback-drill" || *in.Cases[0].CaseID != "case-1" {
		t.Fatal("identity fields must stay verbatim")
	}
}

func TestRedactBodyRefusalFailsClosed(t *testing.T) {
	in := validInput()
	if err := redactBody(2, in); !errors.Is(err, redaction.ErrRulesetNotCarried) {
		t.Fatalf("want ErrRulesetNotCarried, got %v", err)
	}
	in2 := validInput()
	in2.Cases[0].DataClass = "secret"
	if err := redactBody(redaction.RulesetVersion, in2); !errors.Is(err, redaction.ErrDataClass) {
		t.Fatalf("want ErrDataClass, got %v", err)
	}
}

// TestDecodeBodyRedactsBeforeStore pins the persist path: the input the
// handler marshals for the store is the redacted, ruleset-stamped one —
// there is no raw-body branch.
func TestDecodeBodyRedactsBeforeStore(t *testing.T) {
	d := Deps{Ruleset: redaction.RulesetVersion}
	body := `{"name":"drill","cases":[{"caseId":"c1","dataClass":"sensitive",
		"inputs":[{"role":"user","content":"auth: Bearer abc123def456"}]}]}`
	req := httptest.NewRequest("POST", "/v1/workspaces/"+testWorkspace+"/eval-sets", strings.NewReader(body))
	req.SetPathValue("workspaceId", testWorkspace)
	rec := httptest.NewRecorder()
	in, ok := d.decodeBody(rec, req)
	if !ok {
		t.Fatalf("decode refused: %d %s", rec.Code, rec.Body.String())
	}
	if in.Metadata == nil || in.Metadata.RedactionRuleset != redaction.RulesetVersion {
		t.Fatalf("ruleset not stamped: %+v", in.Metadata)
	}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "abc123def456") {
		t.Fatalf("credential reached the store input: %s", raw)
	}
	if !strings.Contains(string(raw), "[REDACTED]") {
		t.Fatalf("content not scrubbed: %s", raw)
	}
}

func TestDecodeBodyRefusals(t *testing.T) {
	d := Deps{Ruleset: redaction.RulesetVersion}
	cases := []struct {
		name     string
		body     string
		wantType string
	}{
		{"not json", `{`, "invalid-input"},
		{"validation failure", `{"cases":[{"caseId":"c1","dataClass":"secret",
			"inputs":[{"role":"user","content":"x"}]}]}`, "invalid-input"},
		{"uncarried requested ruleset", `{"name":"n","metadata":{"redactionRuleset":2},"cases":[]}`,
			"invalid-input"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/v1/workspaces/"+testWorkspace+"/eval-sets", strings.NewReader(tc.body))
			req.SetPathValue("workspaceId", testWorkspace)
			rec := httptest.NewRecorder()
			if _, ok := d.decodeBody(rec, req); ok {
				t.Fatal("expected refusal")
			}
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", rec.Code)
			}
			var p struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
				t.Fatal(err)
			}
			if p.Type != httpxProblemBase+tc.wantType {
				t.Fatalf("type = %q, want %q", p.Type, httpxProblemBase+tc.wantType)
			}
		})
	}
}

const httpxProblemBase = "https://weftplane.io/problems/"

func TestCreateEvalSetRejectsBadPathUUID(t *testing.T) {
	d := Deps{}
	req := httptest.NewRequest("POST", "/v1/workspaces/not-a-uuid/eval-sets", strings.NewReader("{}"))
	rec := httptest.NewRecorder()
	d.createEvalSet(rec, req)
	assertProblem(t, rec, http.StatusBadRequest, "invalid-input")
}

func TestCreateVersionRejectsBadSetID(t *testing.T) {
	d := Deps{}
	req := httptest.NewRequest("POST", "/v1/workspaces/"+testWorkspace+"/eval-sets/x/versions", strings.NewReader("{}"))
	req.SetPathValue("workspaceId", testWorkspace)
	rec := httptest.NewRecorder()
	d.createVersion(rec, req)
	assertProblem(t, rec, http.StatusBadRequest, "invalid-input")
}

func TestGetVersionRejectsBadVersion(t *testing.T) {
	d := Deps{}
	req := httptest.NewRequest("GET", "/v1/workspaces/"+testWorkspace+"/eval-sets/abc/versions/zero", nil)
	req.SetPathValue("workspaceId", testWorkspace)
	req.SetPathValue("setId", "01947c5a-7e89-7dd0-9f61-1f3a9c0b2d42")
	req.SetPathValue("version", "zero")
	rec := httptest.NewRecorder()
	d.getVersion(rec, req)
	assertProblem(t, rec, http.StatusBadRequest, "invalid-input")
}

func TestListEvalSetsRejectsBadLimit(t *testing.T) {
	d := Deps{}
	for _, limit := range []string{"0", "501", "abc"} {
		req := httptest.NewRequest("GET", "/v1/workspaces/"+testWorkspace+"/eval-sets?limit="+limit, nil)
		req.SetPathValue("workspaceId", testWorkspace)
		rec := httptest.NewRecorder()
		d.listEvalSets(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("limit %q: status = %d, want 400", limit, rec.Code)
		}
	}
}

func TestQueryLimitDefaults(t *testing.T) {
	req := httptest.NewRequest("GET", "/v1/workspaces/x/eval-sets", nil)
	if n, ok := queryLimit(httptest.NewRecorder(), req); !ok || n != 50 {
		t.Fatalf("default limit = %d ok=%v, want 50 true", n, ok)
	}
	req = httptest.NewRequest("GET", "/v1/workspaces/x/eval-sets?limit=500", nil)
	if n, ok := queryLimit(httptest.NewRecorder(), req); !ok || n != 500 {
		t.Fatalf("max limit = %d ok=%v, want 500 true", n, ok)
	}
}

func TestUUIDShape(t *testing.T) {
	if !uuidShape(testWorkspace) {
		t.Fatal("valid uuid rejected")
	}
	for _, bad := range []string{"", "xyz", "01947c5a-7e89-7dd0-9f61-1f3a9c0b2d4", "01947c5a_7e89-7dd0-9f61-1f3a9c0b2d41"} {
		if uuidShape(bad) {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func assertProblem(t *testing.T, rec *httptest.ResponseRecorder, status int, typ string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d (body: %s)", rec.Code, status, rec.Body.String())
	}
	var p struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Type != httpxProblemBase+typ {
		t.Fatalf("type = %q, want %q", p.Type, httpxProblemBase+typ)
	}
}
