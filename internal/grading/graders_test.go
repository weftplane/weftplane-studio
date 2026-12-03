package grading

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestGradeExactMatch(t *testing.T) {
	reg := Register(NotConfigured{})
	cases := []struct {
		name    string
		cfg     map[string]any
		ref     string
		output  string
		wantOK  bool
		wantErr bool
	}{
		{"match via reference", nil, "rollback now", "rollback now", true, false},
		{"match via config", map[string]any{"expected": "ok"}, "", "ok", true, false},
		{"mismatch", nil, "expected", "actual", false, false},
		{"trim", map[string]any{"expected": "ok", "trimSpace": true}, "", " ok \n", true, false},
		{"missing expected", nil, "", "anything", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Case{CaseID: "c1", DataClass: "public", Expected: Expected{ReferenceAnswer: tc.ref}}
			if tc.cfg != nil {
				c.Expected.Assertions = []Assertion{{GraderID: ExactMatch, Config: tc.cfg}}
			}
			v, err := reg.Grade(context.Background(), ExactMatch, c, Attempt{FinalOutput: tc.output}, 1)
			if tc.wantErr {
				if !errors.Is(err, ErrInvalidConfig) {
					t.Fatalf("want ErrInvalidConfig, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("err: %v", err)
			}
			if v.Passed != tc.wantOK || v.Score != b2f(tc.wantOK) {
				t.Fatalf("verdict %+v, wantOK %v", v, tc.wantOK)
			}
		})
	}
}

func TestGradeContains(t *testing.T) {
	reg := Register(NotConfigured{})
	c := Case{CaseID: "c1", DataClass: "public",
		Expected: Expected{ReferenceAnswer: "Ran 3 checks"}}
	v, err := reg.Grade(context.Background(), Contains, c, Attempt{FinalOutput: "all good; Ran 3 checks."}, 1)
	if err != nil || !v.Passed {
		t.Fatalf("v=%+v err=%v", v, err)
	}
	if !strings.Contains(v.Reason, "present") {
		t.Fatalf("reason: %q", v.Reason)
	}
	v, err = reg.Grade(context.Background(), Contains, c, Attempt{FinalOutput: "nothing"}, 1)
	if err != nil || v.Passed || v.Score != 0 {
		t.Fatalf("v=%+v err=%v", v, err)
	}
}

func TestGradeRegexRequiredGroups(t *testing.T) {
	reg := Register(NotConfigured{})
	cfg := map[string]any{
		"pattern":        `(?P<verb>roll|hold)\s+back\s+(?P<target>\w+)`,
		"requiredGroups": []any{"verb", "target"},
	}
	v, err := gradeRegexWith(reg, cfg, "we should roll back deploy-7")
	if err != nil || !v.Passed {
		t.Fatalf("want pass: %+v err=%v", v, err)
	}
	v, err = gradeRegexWith(reg, cfg, "no match here")
	if err != nil || v.Passed {
		t.Fatalf("want fail: %+v err=%v", v, err)
	}
	absent := map[string]any{"pattern": `(?P<verb>roll)\s+back`, "requiredGroups": []any{"missing"}}
	if _, err := gradeRegexWith(reg, absent, "roll back x"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("want ErrInvalidConfig for absent group, got %v", err)
	}
	if _, err := gradeRegexWith(reg, nil, "x"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("want ErrInvalidConfig for missing pattern, got %v", err)
	}
	badPattern := map[string]any{"pattern": `(unclosed`}
	if _, err := gradeRegexWith(reg, badPattern, "x"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("want ErrInvalidConfig for uncompilable pattern, got %v", err)
	}
	oversized := map[string]any{"pattern": strings.Repeat("a", 17<<10)}
	if _, err := gradeRegexWith(reg, oversized, "x"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("want ErrInvalidConfig for oversized pattern, got %v", err)
	}
}

func gradeRegexWith(reg *Registry, cfg map[string]any, output string) (Verdict, error) {
	c := Case{CaseID: "c1", DataClass: "public",
		Expected: Expected{Assertions: []Assertion{{GraderID: Regex, Config: cfg}}}}
	return reg.Grade(context.Background(), Regex, c, Attempt{FinalOutput: output}, 1)
}

func TestGradeNumericTolerance(t *testing.T) {
	reg := Register(NotConfigured{})
	cases := []struct {
		name    string
		cfg     map[string]any
		ref     string
		output  string
		wantOK  bool
		wantErr bool
	}{
		{"within tolerance via config", map[string]any{"expected": 42.0, "tolerance": 0.5}, "", "latency was 42.3 ms", true, false},
		{"outside tolerance", map[string]any{"expected": 42.0, "tolerance": 0.1}, "", "42.5", false, false},
		{"exact via reference", nil, "7", "count: 7", true, false},
		{"reference not a number", nil, "seven", "7", false, true},
		{"no expected", map[string]any{}, "", "7", false, true},
		{"no number in output", map[string]any{"expected": 1.0}, "", "none", false, false},
		{"Inf tolerance is absent, not pass-anything", map[string]any{"expected": 42.0, "tolerance": "Inf"}, "", "42.5", false, false},
		{"NaN expected is absent", map[string]any{"expected": 42.0, "tolerance": "NaN"}, "", "42.5", false, false},
		{"Inf reference refused", nil, "Inf", "42", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Case{CaseID: "c1", DataClass: "public", Expected: Expected{ReferenceAnswer: tc.ref}}
			if tc.cfg != nil {
				c.Expected.Assertions = []Assertion{{GraderID: NumericTolerance, Config: tc.cfg}}
			}
			v, err := reg.Grade(context.Background(), NumericTolerance, c, Attempt{FinalOutput: tc.output}, 1)
			if tc.wantErr {
				if !errors.Is(err, ErrInvalidConfig) {
					t.Fatalf("want ErrInvalidConfig, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("err: %v", err)
			}
			if v.Passed != tc.wantOK {
				t.Fatalf("verdict %+v wantOK %v", v, tc.wantOK)
			}
		})
	}
}

func TestGradeToolSequence(t *testing.T) {
	reg := Register(NotConfigured{})
	cfg := map[string]any{"sequence": []any{
		map[string]any{"name": "list_pods", "args": map[string]any{"namespace": "wp-sbx"}},
		map[string]any{"name": "get_logs"},
	}}
	attempt := Attempt{
		FinalOutput: "done",
		ToolCalls: []ToolCall{
			{Name: "list_pods", Args: map[string]any{"namespace": "wp-sbx", "limit": 50.0}},
			{Name: "extra_call"},
			{Name: "get_logs", Args: map[string]any{}},
		},
	}
	v, err := gradeToolSeqWith(reg, cfg, attempt)
	if err != nil || !v.Passed {
		t.Fatalf("want pass: %+v err=%v", v, err)
	}

	reordered := Attempt{ToolCalls: []ToolCall{{Name: "get_logs"}, {Name: "list_pods"}}}
	if v, err := gradeToolSeqWith(reg, cfg, reordered); err != nil || v.Passed {
		t.Fatalf("want fail on order: %+v err=%v", v, err)
	}
	badArgs := Attempt{ToolCalls: []ToolCall{{Name: "list_pods", Args: map[string]any{"namespace": "other"}}}}
	if v, err := gradeToolSeqWith(reg, cfg, badArgs); err != nil || v.Passed {
		t.Fatalf("want fail on args: %+v err=%v", v, err)
	}
	emptyCfg := map[string]any{"sequence": []any{map[string]any{}}}
	if _, err := gradeToolSeqWith(reg, nil, attempt); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("want ErrInvalidConfig without config, got %v", err)
	}
	if _, err := gradeToolSeqWith(reg, emptyCfg, attempt); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("want ErrInvalidConfig for nameless entry, got %v", err)
	}
	deepSchema := map[string]any{"sequence": []any{
		map[string]any{"name": "list_pods", "argsSchema": nestedSchemaObject(300)},
	}}
	if _, err := gradeToolSeqWith(reg, deepSchema, attempt); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("want ErrInvalidConfig for over-deep argsSchema, got %v", err)
	}
}

// nestedSchemaObject builds a schema object nesting levels deep.
func nestedSchemaObject(levels int) map[string]any {
	root := map[string]any{"type": "object"}
	cur := root
	for i := 0; i < levels; i++ {
		next := map[string]any{"type": "object"}
		cur["properties"] = map[string]any{"x": next}
		cur = next
	}
	return root
}

func gradeToolSeqWith(reg *Registry, cfg map[string]any, a Attempt) (Verdict, error) {
	c := Case{CaseID: "c1", DataClass: "public",
		Expected: Expected{Assertions: []Assertion{{GraderID: ToolSequence, Config: cfg}}}}
	return reg.Grade(context.Background(), ToolSequence, c, a, 1)
}

func TestGradeSchemaJSON(t *testing.T) {
	reg := Register(NotConfigured{})
	cfg := map[string]any{"schema": map[string]any{
		"type": "object",
		"properties": map[string]any{
			"action":   map[string]any{"type": "string", "enum": []any{"rollback", "hold"}},
			"severity": map[string]any{"type": "integer", "minimum": 1.0, "maximum": 5.0},
		},
		"required":             []any{"action"},
		"additionalProperties": false,
	}}
	v, err := gradeSchemaWith(reg, cfg, `{"action":"rollback","severity":3}`)
	if err != nil || !v.Passed {
		t.Fatalf("want pass: %+v err=%v", v, err)
	}
	v, err = gradeSchemaWith(reg, cfg, `{"action":"deploy","severity":9,"extra":true}`)
	if err != nil || v.Passed {
		t.Fatalf("want fail: %+v err=%v", v, err)
	}
	for _, want := range []string{"action", "severity", "extra"} {
		if !strings.Contains(v.Reason, want) {
			t.Fatalf("reason should quote path %s: %q", want, v.Reason)
		}
	}
	if v, err := gradeSchemaWith(reg, cfg, `not json`); err != nil || v.Passed {
		t.Fatalf("want fail on non-JSON: %+v err=%v", v, err)
	}
	if _, err := gradeSchemaWith(reg, nil, `{}`); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("want ErrInvalidConfig without schema, got %v", err)
	}
	refCfg := map[string]any{"schema": map[string]any{"type": "object", "$ref": "#/x"}}
	if _, err := gradeSchemaWith(reg, refCfg, `{}`); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("want ErrInvalidConfig for unsupported $ref, got %v", err)
	}
}

func gradeSchemaWith(reg *Registry, cfg map[string]any, output string) (Verdict, error) {
	c := Case{CaseID: "c1", DataClass: "public",
		Expected: Expected{Assertions: []Assertion{{GraderID: SchemaJSON, Config: cfg}}}}
	return reg.Grade(context.Background(), SchemaJSON, c, Attempt{FinalOutput: output}, 1)
}

func TestGradeLLMJudgeNotConfigured(t *testing.T) {
	reg := Register(nil)
	c := Case{CaseID: "c1", DataClass: "sensitive",
		Expected: Expected{Assertions: []Assertion{{GraderID: LLMJudge,
			Config: map[string]any{"rubric": "correctness", "threshold": 0.8}}}}}
	v, err := reg.Grade(context.Background(), LLMJudge, c, Attempt{FinalOutput: "x"}, 1)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if v.Passed || v.Score != 0 || v.Reason != ReasonJudgeNotConfigured {
		t.Fatalf("want typed not-configured verdict, got %+v", v)
	}

	reg = Register(NotConfigured{})
	v, err = reg.Grade(context.Background(), LLMJudge, c, Attempt{FinalOutput: "x"}, 1)
	if err != nil || v.Reason != ReasonJudgeNotConfigured || v.Passed {
		t.Fatalf("placeholder client should yield the typed verdict: %+v err=%v", v, err)
	}
}

func TestGradeRefusesUncarriedRuleset(t *testing.T) {
	reg := Register(NotConfigured{})
	c := Case{CaseID: "c1", DataClass: "sensitive",
		Expected: Expected{ReferenceAnswer: "auth: Bearer abc123def456"}}
	for _, ruleset := range []int{0, 2} {
		if _, err := reg.Grade(context.Background(), ExactMatch, c, Attempt{FinalOutput: "x"}, ruleset); !errors.Is(err, ErrRulesetNotCarried) {
			t.Fatalf("ruleset %d: want ErrRulesetNotCarried, got %v", ruleset, err)
		}
	}
}

type fakeJudge struct{ verdict JudgeVerdict }

func (f fakeJudge) Judge(context.Context, JudgeRequest) (JudgeVerdict, error) {
	return f.verdict, nil
}

func TestGradeRedactsReason(t *testing.T) {
	// Grader prose is persisted verbatim, so Grade must scrub it through
	// the ruleset before return — even when the prose originates from a
	// remote judge.
	reg := Register(fakeJudge{verdict: JudgeVerdict{
		Score:  0.9,
		Reason: "output correct; request used auth: Bearer abc123def456",
	}})
	c := Case{CaseID: "c1", DataClass: "sensitive",
		Expected: Expected{Assertions: []Assertion{{GraderID: LLMJudge,
			Config: map[string]any{"rubric": "correctness"}}}}}
	v, err := reg.Grade(context.Background(), LLMJudge, c, Attempt{FinalOutput: "x"}, 1)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if strings.Contains(strings.ToLower(v.Reason), "abc123def456") {
		t.Fatalf("credential survived in reason: %q", v.Reason)
	}
	if !strings.Contains(v.Reason, "[REDACTED]") {
		t.Fatalf("reason not scrubbed through the ruleset: %q", v.Reason)
	}
	if !v.Passed || v.Score != 0.9 {
		t.Fatalf("judge verdict score should carry through: %+v", v)
	}
}

func TestGradeUnknownGrader(t *testing.T) {
	reg := Register(NotConfigured{})
	c := Case{CaseID: "c1", DataClass: "public"}
	if _, err := reg.Grade(context.Background(), "custom-wasm", c, Attempt{}, 1); !errors.Is(err, ErrUnknownGrader) {
		t.Fatalf("want ErrUnknownGrader, got %v", err)
	}
}

func TestBuiltInList(t *testing.T) {
	got := BuiltIn()
	if len(got) != 7 {
		t.Fatalf("built-in set: %v", got)
	}
	for _, id := range got {
		if !IsBuiltIn(id) {
			t.Fatalf("IsBuiltIn(%q) false", id)
		}
	}
	if IsBuiltIn("semantic-similarity") {
		t.Fatal("custom grader id accepted")
	}
}

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}
