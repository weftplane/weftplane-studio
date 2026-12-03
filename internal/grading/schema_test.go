package grading

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestValidateJSON(t *testing.T) {
	cases := []struct {
		name     string
		schema   any
		doc      string
		want     int
		wantPath string
	}{
		{"true schema", true, `1`, 0, ""},
		{"false schema", false, `1`, 1, "$"},
		{"type ok", map[string]any{"type": "string"}, `"x"`, 0, ""},
		{"type mismatch", map[string]any{"type": "string"}, `1`, 1, "$"},
		{"type list", map[string]any{"type": []any{"string", "null"}}, `null`, 0, ""},
		{"integer ok", map[string]any{"type": "integer"}, `3`, 0, ""},
		{"integer rejects fraction", map[string]any{"type": "integer"}, `3.5`, 1, "$"},
		{"number ok", map[string]any{"type": "number"}, `3.5`, 0, ""},
		{"enum miss", map[string]any{"enum": []any{"a", "b"}}, `"c"`, 1, "$"},
		{"enum hit", map[string]any{"enum": []any{"a", "b"}}, `"a"`, 0, ""},
		{"const ok", map[string]any{"const": "k"}, `"k"`, 0, ""},
		{"const miss", map[string]any{"const": "k"}, `"j"`, 1, "$"},
		{"required missing", map[string]any{"required": []any{"a"}}, `{}`, 1, "$"},
		{"minimum", map[string]any{"minimum": 1.0}, `0.5`, 1, "$"},
		{"exclusiveMaximum", map[string]any{"exclusiveMaximum": 5.0}, `5`, 1, "$"},
		{"multipleOf miss", map[string]any{"multipleOf": 2.0}, `3`, 1, "$"},
		{"multipleOf zero divides nothing", map[string]any{"multipleOf": 0.0}, `3`, 0, ""},
		{"maxLength", map[string]any{"maxLength": 2.0}, `"abc"`, 1, "$"},
		{"minLength", map[string]any{"minLength": 3.0}, `"ab"`, 1, "$"},
		{"pattern", map[string]any{"pattern": `^\d+$`}, `"abc"`, 1, "$"},
		{"maxItems", map[string]any{"maxItems": 1.0}, `[1,2]`, 1, "$"},
		{"minItems", map[string]any{"minItems": 2.0}, `[1]`, 1, "$"},
		{"uniqueItems", map[string]any{"uniqueItems": true}, `[1,1]`, 1, "$"},
		{"items", map[string]any{"items": map[string]any{"type": "integer"}}, `[1,"x"]`, 1, "$[1]"},
		{"prefixItems then items", map[string]any{
			"prefixItems": []any{map[string]any{"type": "string"}},
			"items":       map[string]any{"type": "integer"},
		}, `["a","b"]`, 1, "$[1]"},
		{"prefixItems prefix passes", map[string]any{
			"prefixItems": []any{map[string]any{"type": "string"}},
		}, `["a",1]`, 0, ""},
		{"properties nested", map[string]any{
			"properties": map[string]any{"a": map[string]any{
				"properties": map[string]any{"b": map[string]any{"type": "integer"}},
			}},
		}, `{"a":{"b":"x"}}`, 1, "$.a.b"},
		{"additionalProperties false", map[string]any{"additionalProperties": false}, `{"x":1}`, 1, "$.x"},
		{"patternProperties", map[string]any{
			"patternProperties": map[string]any{"^s_": map[string]any{"type": "integer"}},
		}, `{"s_x":"y"}`, 1, "$.s_x"},
		{"propertyNames", map[string]any{"propertyNames": map[string]any{"maxLength": 2.0}}, `{"abc":1}`, 1, "$.abc"},
		{"allOf", map[string]any{"allOf": []any{
			map[string]any{"type": "integer"}, map[string]any{"minimum": 5.0},
		}}, `3`, 1, "$"},
		{"anyOf none", map[string]any{"anyOf": []any{
			map[string]any{"type": "string"}, map[string]any{"type": "null"},
		}}, `1`, 1, "$"},
		{"anyOf hit", map[string]any{"anyOf": []any{
			map[string]any{"type": "string"}, map[string]any{"type": "null"},
		}}, `null`, 0, ""},
		{"oneOf exactly one", map[string]any{"oneOf": []any{
			map[string]any{"type": "integer"}, map[string]any{"minimum": 0.0},
		}}, `3`, 1, "$"},
		{"oneOf single", map[string]any{"oneOf": []any{map[string]any{"type": "string"}}}, `"s"`, 0, ""},
		{"not", map[string]any{"not": map[string]any{"type": "integer"}}, `1`, 1, "$"},
		{"if then", map[string]any{
			"if":   map[string]any{"type": "integer"},
			"then": map[string]any{"minimum": 5.0},
		}, `3`, 1, "$"},
		{"if else", map[string]any{
			"if":   map[string]any{"type": "integer"},
			"else": map[string]any{"type": "string"},
		}, `"s"`, 0, ""},
		{"unsupported $ref", map[string]any{"$ref": "#/x"}, `1`, 1, ""},
		{"unsupported contains", map[string]any{"contains": map[string]any{"const": 1.0}}, `[1]`, 1, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var doc any
			if err := json.Unmarshal([]byte(tc.doc), &doc); err != nil {
				t.Fatalf("bad test doc: %v", err)
			}
			vs := validateJSON(tc.schema, doc)
			if len(vs) != tc.want {
				t.Fatalf("violations = %d (%+v), want %d", len(vs), vs, tc.want)
			}
			if tc.wantPath != "" && len(vs) > 0 && vs[0].path != tc.wantPath {
				t.Fatalf("path = %q, want %q", vs[0].path, tc.wantPath)
			}
		})
	}
}

func TestValidateJSONUnsupportedKeywordFailsClosed(t *testing.T) {
	for _, kw := range []string{"$ref", "$dynamicRef", "$dynamicAnchor", "contains",
		"unevaluatedItems", "unevaluatedProperties", "dependentRequired",
		"dependentSchemas", "dependencies"} {
		schema := map[string]any{kw: map[string]any{}}
		vs := validateJSON(schema, map[string]any{})
		if len(vs) != 1 || vs[0].keyword != kw {
			t.Fatalf("keyword %q: violations %+v", kw, vs)
		}
		if !strings.Contains(vs[0].message, kw) {
			t.Fatalf("keyword %q message should name it: %q", kw, vs[0].message)
		}
	}
}

func TestValidateJSONNestedUnsupportedKeyword(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"x": map[string]any{"contains": true},
		},
	}
	vs := validateJSON(schema, map[string]any{"x": []any{}})
	if len(vs) != 1 || vs[0].keyword != "contains" {
		t.Fatalf("nested unsupported keyword not surfaced: %+v", vs)
	}
}

func TestValidateJSONBadSchemaShape(t *testing.T) {
	vs := validateJSON("not a schema", map[string]any{})
	if len(vs) != 1 {
		t.Fatalf("violations %+v, want 1", vs)
	}
}

func TestSchemaPatternLengthCap(t *testing.T) {
	long := strings.Repeat("a", 17<<10)
	reg := Register(NotConfigured{})
	if _, err := gradeSchemaWith(reg, map[string]any{"schema": map[string]any{"pattern": long}}, `"x"`); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("want ErrInvalidConfig for oversized pattern, got %v", err)
	}
	props := map[string]any{"patternProperties": map[string]any{long: map[string]any{"type": "string"}}}
	if _, err := gradeSchemaWith(reg, map[string]any{"schema": props}, `{}`); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("want ErrInvalidConfig for oversized patternProperties key, got %v", err)
	}
}

func TestSchemaDepthCap(t *testing.T) {
	reg := Register(NotConfigured{})
	shallow := nestedSchemaObject(100)
	if _, err := gradeSchemaWith(reg, map[string]any{"schema": shallow}, `{}`); err != nil {
		t.Fatalf("depth within cap should be allowed: %v", err)
	}
	tooDeep := nestedSchemaObject(300)
	if _, err := gradeSchemaWith(reg, map[string]any{"schema": tooDeep}, `{}`); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("want ErrInvalidConfig for over-deep schema, got %v", err)
	}
}

// TestValidateAtDepthGuard pins the structural guard: the walk itself
// refuses over-deep schema nesting even when reached without the
// pre-scan (a doc must carry the nesting to drive the descent).
func TestValidateAtDepthGuard(t *testing.T) {
	vs := validateJSON(nestedSchemaObject(300), nestedDoc(300))
	if len(vs) != 1 || vs[0].keyword != "maxDepth" {
		t.Fatalf("want single maxDepth violation, got %+v", vs)
	}
	if vs := validateJSON(nestedSchemaObject(100), nestedDoc(100)); len(vs) != 0 {
		t.Fatalf("depth within cap should validate clean, got %+v", vs)
	}
}

func nestedDoc(levels int) map[string]any {
	root := map[string]any{}
	cur := root
	for i := 0; i < levels; i++ {
		next := map[string]any{}
		cur["x"] = next
		cur = next
	}
	return root
}
