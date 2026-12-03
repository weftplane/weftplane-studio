package grading

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// The built-in graders. All are local (studio-api) and deterministic in
// their config; each returns a failed verdict (score 0) with grader
// prose for a miss, and an error only when the config cannot produce an
// honest verdict at all.

// cfgStr returns a string config value, falling back to def.
func cfgStr(cfg map[string]any, key, def string) (string, bool) {
	if cfg == nil {
		return def, def != ""
	}
	if v, ok := cfg[key].(string); ok && v != "" {
		return v, true
	}
	return def, def != ""
}

// cfgBool returns a boolean config value, default false.
func cfgBool(cfg map[string]any, key string) bool {
	if cfg == nil {
		return false
	}
	v, _ := cfg[key].(bool)
	return v
}

// cfgFloat returns a float config value (json numbers decode as
// float64), reporting presence. Non-finite values are rejected: an "Inf"
// tolerance would pass anything, and ParseFloat admits the strings.
func cfgFloat(cfg map[string]any, key string) (float64, bool) {
	if cfg == nil {
		return 0, false
	}
	switch v := cfg[key].(type) {
	case float64:
		return v, isFinite(v)
	case json.Number:
		f, err := v.Float64()
		return f, err == nil && isFinite(f)
	case string:
		f, err := strconv.ParseFloat(v, 64)
		return f, err == nil && isFinite(f)
	}
	return 0, false
}

func isFinite(f float64) bool {
	return !math.IsInf(f, 0) && !math.IsNaN(f)
}

// gradeExactMatch implements string equality on the final output
// (§4.2). Config: expected (or the case reference answer), trimSpace.
func gradeExactMatch(c Case, a Attempt, cfg map[string]any) (Verdict, error) {
	exp, ok := cfgStr(cfg, "expected", c.Expected.ReferenceAnswer)
	if !ok {
		return Verdict{}, fmt.Errorf("%w: exact-match needs an expected value", ErrInvalidConfig)
	}
	got, want := a.FinalOutput, exp
	if cfgBool(cfg, "trimSpace") {
		got, want = strings.TrimSpace(got), strings.TrimSpace(want)
	}
	if got == want {
		return Verdict{Score: 1, Passed: true, Reason: "output matched the expected value exactly"}, nil
	}
	return Verdict{Score: 0, Passed: false, Reason: "output did not match the expected value"}, nil
}

// gradeContains implements substring on the final output (§4.2).
// Config: expected (or the case reference answer), caseInsensitive.
func gradeContains(c Case, a Attempt, cfg map[string]any) (Verdict, error) {
	exp, ok := cfgStr(cfg, "expected", c.Expected.ReferenceAnswer)
	if !ok {
		return Verdict{}, fmt.Errorf("%w: contains needs an expected substring", ErrInvalidConfig)
	}
	got, want := a.FinalOutput, exp
	if cfgBool(cfg, "caseInsensitive") {
		got, want = strings.ToLower(got), strings.ToLower(want)
	}
	if strings.Contains(got, want) {
		return Verdict{Score: 1, Passed: true, Reason: "expected substring present"}, nil
	}
	return Verdict{Score: 0, Passed: false, Reason: "expected substring absent"}, nil
}

// gradeRegex implements a named-capture pattern with required groups
// (§4.2). Config: pattern (required), requiredGroups. Go's regexp is
// RE2 — linear time by construction — so a hostile pattern from eval
// fixtures cannot backtrack-catastrophize; no guard exists or is needed
// (the Lens ruleset relies on the same property).
func gradeRegex(c Case, a Attempt, cfg map[string]any) (Verdict, error) {
	pattern, ok := cfgStr(cfg, "pattern", "")
	if !ok {
		return Verdict{}, fmt.Errorf("%w: regex needs a pattern", ErrInvalidConfig)
	}
	if len(pattern) > maxPatternBytes {
		return Verdict{}, fmt.Errorf("%w: pattern exceeds %d bytes", ErrInvalidConfig, maxPatternBytes)
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return Verdict{}, fmt.Errorf("%w: pattern does not compile: %v", ErrInvalidConfig, err)
	}
	m := re.FindStringSubmatch(a.FinalOutput)
	if m == nil {
		return Verdict{Score: 0, Passed: false, Reason: "output does not match the required pattern"}, nil
	}
	if cfg != nil {
		groups, _ := cfg["requiredGroups"].([]any)
		for _, g := range groups {
			name, ok := g.(string)
			if !ok {
				return Verdict{}, fmt.Errorf("%w: requiredGroups entries must be strings", ErrInvalidConfig)
			}
			idx := re.SubexpIndex(name)
			if idx < 0 {
				return Verdict{}, fmt.Errorf("%w: pattern has no group %q", ErrInvalidConfig, name)
			}
			if m[idx] == "" {
				return Verdict{Score: 0, Passed: false,
					Reason: fmt.Sprintf("required group %q empty in the match", name)}, nil
			}
		}
	}
	return Verdict{Score: 1, Passed: true, Reason: "output matched the required pattern"}, nil
}

// gradeSchemaJSON parses the final output as JSON and validates it
// against the embedded schema (§4.2); the reason quotes the violating
// paths.
func gradeSchemaJSON(a Attempt, cfg map[string]any) (Verdict, error) {
	schema, ok := cfg["schema"].(map[string]any)
	if !ok {
		return Verdict{}, fmt.Errorf("%w: schema-json needs a schema object", ErrInvalidConfig)
	}
	if schemaLimitsExceeded(schema) {
		return Verdict{}, fmt.Errorf("%w: schema exceeds pattern-size or nesting limits", ErrInvalidConfig)
	}
	var doc any
	if err := json.Unmarshal([]byte(a.FinalOutput), &doc); err != nil {
		return Verdict{Score: 0, Passed: false, Reason: "output is not valid JSON"}, nil
	}
	violations := validateJSON(schema, doc)
	for _, v := range violations {
		if unsupportedAsserters[v.keyword] || v.keyword == "maxDepth" {
			return Verdict{}, fmt.Errorf("%w: schema uses unsupported keyword %q", ErrInvalidConfig, v.keyword)
		}
	}
	if len(violations) == 0 {
		return Verdict{Score: 1, Passed: true, Reason: "output validates against the schema"}, nil
	}
	const maxQuoted = 5
	quoted := make([]string, 0, min(len(violations), maxQuoted))
	for _, v := range violations {
		if len(quoted) == maxQuoted {
			break
		}
		quoted = append(quoted, v.path+": "+v.message)
	}
	reason := strings.Join(quoted, "; ")
	if len(violations) > maxQuoted {
		reason += fmt.Sprintf("; (+%d more violations)", len(violations)-maxQuoted)
	}
	return Verdict{Score: 0, Passed: false, Reason: reason}, nil
}

// gradeNumericTolerance implements "extracted number within ±tolerance"
// (§4.2). Config: expected (or the case reference answer parsed as a
// number), tolerance (default 0).
func gradeNumericTolerance(c Case, a Attempt, cfg map[string]any) (Verdict, error) {
	want, err := expectedNumber(c, cfg)
	if err != nil {
		return Verdict{}, err
	}
	tol := 0.0
	if t, ok := cfgFloat(cfg, "tolerance"); ok {
		tol = t
	}
	got, found := firstNumber(a.FinalOutput)
	if !found {
		return Verdict{Score: 0, Passed: false, Reason: "no number found in the output"}, nil
	}
	if abs(got-want) <= tol {
		return Verdict{Score: 1, Passed: true,
			Reason: fmt.Sprintf("extracted %g within ±%g of %g", got, tol, want)}, nil
	}
	return Verdict{Score: 0, Passed: false,
		Reason: fmt.Sprintf("extracted %g outside ±%g of %g", got, tol, want)}, nil
}

// expectedNumber resolves the expected value: config, else the
// reference answer parsed as a number (config errors surface before any
// extraction).
func expectedNumber(c Case, cfg map[string]any) (float64, error) {
	if f, ok := cfgFloat(cfg, "expected"); ok {
		return f, nil
	}
	ref := strings.TrimSpace(c.Expected.ReferenceAnswer)
	if ref == "" {
		return 0, fmt.Errorf("%w: numeric-tolerance needs an expected number", ErrInvalidConfig)
	}
	f, err := strconv.ParseFloat(ref, 64)
	if err != nil || !isFinite(f) {
		return 0, fmt.Errorf("%w: reference answer is not a number", ErrInvalidConfig)
	}
	return f, nil
}

var numberPattern = regexp.MustCompile(`-?[0-9]+(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?`)

// firstNumber extracts the first numeric token of s.
func firstNumber(s string) (float64, bool) {
	m := numberPattern.FindString(s)
	if m == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(m, 64)
	return f, err == nil
}

func abs(f float64) float64 {
	if f < 0 {
		return -f
	}
	return f
}

// gradeToolSequence implements "expected ordered subset of MCP tool
// calls with argument schema match (from the case's expected
// assertions)" (§4.2). Config: sequence, a list of
// {name, args?, argsSchema?}; the observed calls must contain the named
// calls as an ordered subsequence, args keys must deep-equal, and
// argsSchema validates the observed arguments.
func gradeToolSequence(a Attempt, cfg map[string]any) (Verdict, error) {
	if cfg == nil {
		return Verdict{}, fmt.Errorf("%w: tool-sequence needs a sequence", ErrInvalidConfig)
	}
	raw, ok := cfg["sequence"].([]any)
	if !ok {
		return Verdict{}, fmt.Errorf("%w: tool-sequence needs a sequence", ErrInvalidConfig)
	}
	pos := 0
	for i, e := range raw {
		entry, ok := e.(map[string]any)
		if !ok {
			return Verdict{}, fmt.Errorf("%w: sequence entry %d is not an object", ErrInvalidConfig, i)
		}
		name, _ := entry["name"].(string)
		if name == "" {
			return Verdict{}, fmt.Errorf("%w: sequence entry %d has no name", ErrInvalidConfig, i)
		}
		if s, ok := entry["argsSchema"]; ok && schemaLimitsExceeded(s) {
			return Verdict{}, fmt.Errorf("%w: sequence entry %d argsSchema exceeds limits", ErrInvalidConfig, i)
		}
		matched := -1
		for j := pos; j < len(a.ToolCalls); j++ {
			if a.ToolCalls[j].Name == name {
				matched = j
				break
			}
		}
		if matched < 0 {
			return Verdict{Score: 0, Passed: false,
				Reason: fmt.Sprintf("expected tool call %q missing or out of order", name)}, nil
		}
		if err := toolCallArgsMatch(name, a.ToolCalls[matched], entry); err != nil {
			return Verdict{Score: 0, Passed: false, Reason: err.Error()}, nil
		}
		pos = matched + 1
	}
	return Verdict{Score: 1, Passed: true, Reason: "observed tool calls matched the expected sequence"}, nil
}

// toolCallArgsMatch checks one matched call's arguments against the
// expected entry's args (deep-equal on the provided keys) and
// argsSchema (validation fail-closed on unsupported keywords).
func toolCallArgsMatch(name string, call ToolCall, entry map[string]any) error {
	if args, ok := entry["args"].(map[string]any); ok {
		for k, want := range args {
			got, present := call.Args[k]
			if !present {
				return fmt.Errorf("tool call %q missing argument %q", name, k)
			}
			if !jsonEqual(got, want) {
				return fmt.Errorf("tool call %q argument %q does not match", name, k)
			}
		}
	}
	if schema, ok := entry["argsSchema"].(map[string]any); ok {
		violations := validateJSON(schema, call.Args)
		if len(violations) > 0 {
			return fmt.Errorf("tool call %q arguments violate the schema at %s", name, violations[0].path)
		}
	}
	return nil
}

// jsonEqual compares two decoded JSON values for deep equality,
// normalizing numbers that decode from different literals.
func jsonEqual(got, want any) bool {
	gj, gerr := json.Marshal(got)
	wj, werr := json.Marshal(want)
	if gerr != nil || werr != nil {
		return false
	}
	return string(gj) == string(wj)
}
