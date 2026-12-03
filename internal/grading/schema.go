package grading

import (
	"fmt"
	"math"
	"regexp"
	"strings"
)

// A pragmatic draft-2020-12 core validator for the schema-json grader:
// the output is validated against the schema embedded in the grader
// config, returning violation paths for the reason prose. Boolean
// schemas, the core assertion keywords, and combinators are supported;
// a schema carrying a known keyword this validator cannot assert
// ($ref, contains, …) is an ErrInvalidConfig — fail-closed, never a
// silent pass. Unknown keywords are ignored per the JSON Schema core
// specification. Author-controlled compile amplification is capped: an
// individual pattern over maxPatternBytes or nesting deeper than
// maxSchemaDepth refuses the schema before any compile or walk
// (encoding/json itself imposes no depth cap).

// maxPatternBytes bounds one author-supplied pattern string; a regexp
// compile cost grows with pattern size.
const maxPatternBytes = 16 << 10

// maxSchemaDepth bounds JSON container depth in a schema. Both the
// limit scan and validateAt's recursion are bounded by it.
const maxSchemaDepth = 256

// schemaLimitsExceeded reports whether schema carries a pattern string
// longer than maxPatternBytes or nests deeper than maxSchemaDepth. The
// walk returns at the first violation, so it never recurses past the
// cap it enforces.
func schemaLimitsExceeded(schema any) bool {
	return scanLimits(schema, 0)
}

func scanLimits(schema any, depth int) bool {
	if depth > maxSchemaDepth {
		return true
	}
	switch s := schema.(type) {
	case map[string]any:
		for k, v := range s {
			switch k {
			case "pattern":
				if str, ok := v.(string); ok && len(str) > maxPatternBytes {
					return true
				}
			case "patternProperties":
				if props, ok := v.(map[string]any); ok {
					for pk := range props {
						if len(pk) > maxPatternBytes {
							return true
						}
					}
				}
			}
			if scanLimits(v, depth+1) {
				return true
			}
		}
	case []any:
		for _, v := range s {
			if scanLimits(v, depth+1) {
				return true
			}
		}
	}
	return false
}

// unsupportedAsserters are keywords that can constrain an instance but
// have no implementation here; their presence refuses the schema rather
// than passing silently.
var unsupportedAsserters = map[string]bool{
	"$ref":                  true,
	"$dynamicRef":           true,
	"$dynamicAnchor":        true,
	"contains":              true,
	"unevaluatedItems":      true,
	"unevaluatedProperties": true,
	"dependentRequired":     true,
	"dependentSchemas":      true,
	"dependencies":          true,
}

type violation struct {
	path    string // instance path, "$.a.b[0]" form
	keyword string
	message string
}

func violationf(path, keyword, format string, args ...any) violation {
	return violation{path: path, keyword: keyword, message: fmt.Sprintf(format, args...)}
}

// validateJSON validates doc against schema, returning all violations.
func validateJSON(schema any, doc any) []violation {
	return validateAt(schema, doc, "$", "$", 0)
}

// validateAt validates doc at instance-path inst whose schema came from
// schemaPath (for violation messages). depth tracks schema descent; a
// schema nesting past maxSchemaDepth is refused here as well as by the
// pre-scan, so no caller path can walk an unbounded schema.
func validateAt(schema, doc any, inst, schemaPath string, depth int) []violation {
	if depth > maxSchemaDepth {
		return []violation{violationf(schemaPath, "maxDepth",
			"schema nesting exceeds the %d-level cap", maxSchemaDepth)}
	}
	switch s := schema.(type) {
	case bool:
		if s {
			return nil
		}
		return []violation{violationf(inst, "false", "schema is false; nothing validates")}
	case map[string]any:
		for kw := range unsupportedAsserters {
			if _, ok := s[kw]; ok {
				return []violation{violationf(schemaPath, kw,
					"schema uses unsupported keyword %q", kw)}
			}
		}
		return assertKeywords(s, doc, inst, depth)
	default:
		return []violation{violationf(schemaPath, "schema", "schema is not an object or boolean")}
	}
}

// assertKeywords applies every keyword of s to doc.
func assertKeywords(s map[string]any, doc any, inst string, depth int) []violation {
	var errs []violation
	violate := func(keyword, format string, args ...any) {
		errs = append(errs, violationf(inst, keyword, format, args...))
	}

	if kw, ok := s["type"]; ok {
		if err := assertType(kw, doc); err != nil {
			violate("type", "%s", err.Error())
		}
	}
	if kw, ok := s["enum"]; ok {
		enum, _ := kw.([]any)
		if !containsValue(enum, doc) {
			violate("enum", "value is not one of the enumerated values")
		}
	}
	if kw, ok := s["const"]; ok {
		if !jsonEqual(kw, doc) {
			violate("const", "value does not equal the const")
		}
	}
	if f, ok := numberAt(doc); ok {
		errs = append(errs, assertNumber(s, f, inst)...)
	} else if str, ok := doc.(string); ok {
		errs = append(errs, assertString(s, str, inst)...)
	} else if arr, ok := doc.([]any); ok {
		errs = append(errs, assertArray(s, arr, inst, depth)...)
	} else if obj, ok := doc.(map[string]any); ok {
		errs = append(errs, assertObject(s, obj, inst, depth)...)
	}
	errs = append(errs, assertCombinators(s, doc, inst, depth)...)
	return errs
}

// assertType checks the type keyword (string or array of strings);
// "integer" matches whole numbers per draft 2020-12.
func assertType(kw any, doc any) error {
	switch t := kw.(type) {
	case string:
		if !typeMatches(t, doc) {
			return fmt.Errorf("expected type %s", t)
		}
	case []any:
		var want []string
		for _, e := range t {
			name, ok := e.(string)
			if !ok {
				return fmt.Errorf("type entries must be strings")
			}
			want = append(want, name)
		}
		for _, name := range want {
			if typeMatches(name, doc) {
				return nil
			}
		}
		return fmt.Errorf("expected type one of %s", strings.Join(want, ", "))
	default:
		return fmt.Errorf("type keyword must be a string or array")
	}
	return nil
}

func typeMatches(name string, doc any) bool {
	switch name {
	case "object":
		_, ok := doc.(map[string]any)
		return ok
	case "array":
		_, ok := doc.([]any)
		return ok
	case "string":
		_, ok := doc.(string)
		return ok
	case "boolean":
		_, ok := doc.(bool)
		return ok
	case "null":
		return doc == nil
	case "number":
		_, ok := numberAt(doc)
		return ok
	case "integer":
		f, ok := numberAt(doc)
		return ok && f == math.Trunc(f)
	}
	return false
}

// numberAt reports doc as a JSON number (float64 after decode).
func numberAt(doc any) (float64, bool) {
	f, ok := doc.(float64)
	return f, ok
}

func assertNumber(s map[string]any, f float64, inst string) []violation {
	var errs []violation
	if m, ok := s["multipleOf"]; ok {
		div, _ := m.(float64)
		if div > 0 {
			q := f / div
			if math.Abs(q-math.Round(q)) > 1e-9 {
				errs = append(errs, violationf(inst, "multipleOf", "%g is not a multiple of %g", f, div))
			}
		}
	}
	if m, ok := s["maximum"].(float64); ok && f > m {
		errs = append(errs, violationf(inst, "maximum", "%g exceeds maximum %g", f, m))
	}
	if m, ok := s["exclusiveMaximum"].(float64); ok && f >= m {
		errs = append(errs, violationf(inst, "exclusiveMaximum", "%g is not below %g", f, m))
	}
	if m, ok := s["minimum"].(float64); ok && f < m {
		errs = append(errs, violationf(inst, "minimum", "%g is below minimum %g", f, m))
	}
	if m, ok := s["exclusiveMinimum"].(float64); ok && f <= m {
		errs = append(errs, violationf(inst, "exclusiveMinimum", "%g is not above %g", f, m))
	}
	return errs
}

func assertString(s map[string]any, str string, inst string) []violation {
	var errs []violation
	if m, ok := s["maxLength"].(float64); ok && utf8Len(str) > int(m) {
		errs = append(errs, violationf(inst, "maxLength", "string longer than %d", int(m)))
	}
	if m, ok := s["minLength"].(float64); ok && utf8Len(str) < int(m) {
		errs = append(errs, violationf(inst, "minLength", "string shorter than %d", int(m)))
	}
	if m, ok := s["pattern"].(string); ok {
		re, err := regexp.Compile(m)
		if err != nil {
			errs = append(errs, violationf(inst, "pattern", "schema pattern does not compile"))
			return errs
		}
		if !re.MatchString(str) {
			errs = append(errs, violationf(inst, "pattern", "string does not match the pattern"))
		}
	}
	return errs
}

func assertArray(s map[string]any, arr []any, inst string, depth int) []violation {
	var errs []violation
	if m, ok := s["maxItems"].(float64); ok && len(arr) > int(m) {
		errs = append(errs, violationf(inst, "maxItems", "array longer than %d", int(m)))
	}
	if m, ok := s["minItems"].(float64); ok && len(arr) < int(m) {
		errs = append(errs, violationf(inst, "minItems", "array shorter than %d", int(m)))
	}
	if u, ok := s["uniqueItems"].(bool); ok && u && !uniqueJSON(arr) {
		errs = append(errs, violationf(inst, "uniqueItems", "array items are not unique"))
	}
	if prefix, ok := s["prefixItems"].([]any); ok {
		for i, sub := range prefix {
			if i >= len(arr) {
				break
			}
			errs = append(errs, validateAt(sub, arr[i], itemPath(inst, i), "prefixItems", depth+1)...)
		}
	}
	if items, ok := s["items"]; ok {
		start := 0
		if prefix, ok := s["prefixItems"].([]any); ok {
			start = len(prefix)
		}
		for i := start; i < len(arr); i++ {
			errs = append(errs, validateAt(items, arr[i], itemPath(inst, i), "items", depth+1)...)
		}
	}
	return errs
}

func assertObject(s map[string]any, obj map[string]any, inst string, depth int) []violation {
	var errs []violation
	if m, ok := s["maxProperties"].(float64); ok && len(obj) > int(m) {
		errs = append(errs, violationf(inst, "maxProperties", "object has more than %d properties", int(m)))
	}
	if m, ok := s["minProperties"].(float64); ok && len(obj) < int(m) {
		errs = append(errs, violationf(inst, "minProperties", "object has fewer than %d properties", int(m)))
	}
	if req, ok := s["required"].([]any); ok {
		for _, r := range req {
			name, _ := r.(string)
			if _, present := obj[name]; !present {
				errs = append(errs, violationf(inst, "required", "missing required property %q", name))
			}
		}
	}
	props, _ := s["properties"].(map[string]any)
	patternProps, _ := s["patternProperties"].(map[string]any)
	var compiled []compiledPattern
	for pat, sub := range patternProps {
		re, err := regexp.Compile(pat)
		if err != nil {
			errs = append(errs, violationf(inst, "patternProperties", "schema pattern %q does not compile", pat))
			continue
		}
		compiled = append(compiled, compiledPattern{re: re, sub: sub})
	}
	additional, hasAdditional := s["additionalProperties"]
	for name, val := range obj {
		instPath := inst + "." + name
		if sub, ok := props[name]; ok {
			errs = append(errs, validateAt(sub, val, instPath, "properties", depth+1)...)
			continue
		}
		matchedPattern := false
		for _, cp := range compiled {
			if cp.re.MatchString(name) {
				matchedPattern = true
				errs = append(errs, validateAt(cp.sub, val, instPath, "patternProperties", depth+1)...)
			}
		}
		if matchedPattern {
			continue
		}
		if hasAdditional {
			errs = append(errs, validateAt(additional, val, instPath, "additionalProperties", depth+1)...)
		}
	}
	if pn, ok := s["propertyNames"]; ok {
		for name := range obj {
			errs = append(errs, validateAt(pn, name, inst+"."+name, "propertyNames", depth+1)...)
		}
	}
	return errs
}

type compiledPattern struct {
	re  *regexp.Regexp
	sub any
}

func assertCombinators(s map[string]any, doc any, inst string, depth int) []violation {
	var errs []violation
	if subs, ok := s["allOf"].([]any); ok {
		for i, sub := range subs {
			errs = append(errs, validateAt(sub, doc, inst, fmt.Sprintf("allOf[%d]", i), depth+1)...)
		}
	}
	if subs, ok := s["anyOf"].([]any); ok {
		okAny := false
		for _, sub := range subs {
			if len(validateAt(sub, doc, inst, "anyOf", depth+1)) == 0 {
				okAny = true
				break
			}
		}
		if !okAny {
			errs = append(errs, violationf(inst, "anyOf", "value matches none of the anyOf schemas"))
		}
	}
	if subs, ok := s["oneOf"].([]any); ok {
		matches := 0
		for _, sub := range subs {
			if len(validateAt(sub, doc, inst, "oneOf", depth+1)) == 0 {
				matches++
			}
		}
		if matches != 1 {
			errs = append(errs, violationf(inst, "oneOf", "value matches %d oneOf schemas, want exactly 1", matches))
		}
	}
	if sub, ok := s["not"]; ok {
		if len(validateAt(sub, doc, inst, "not", depth+1)) == 0 {
			errs = append(errs, violationf(inst, "not", "value matches the forbidden schema"))
		}
	}
	if cond, ok := s["if"]; ok {
		if len(validateAt(cond, doc, inst, "if", depth+1)) == 0 {
			if then, ok := s["then"]; ok {
				errs = append(errs, validateAt(then, doc, inst, "then", depth+1)...)
			}
		} else if els, ok := s["else"]; ok {
			errs = append(errs, validateAt(els, doc, inst, "else", depth+1)...)
		}
	}
	return errs
}

func containsValue(enum []any, doc any) bool {
	for _, e := range enum {
		if jsonEqual(e, doc) {
			return true
		}
	}
	return false
}

func uniqueJSON(arr []any) bool {
	seen := map[string]bool{}
	for _, v := range arr {
		k := jsonKey(v)
		if seen[k] {
			return false
		}
		seen[k] = true
	}
	return true
}

func jsonKey(v any) string {
	return fmt.Sprintf("%#v", v)
}

func utf8Len(s string) int {
	n := 0
	for range s {
		n++
	}
	return n
}

func itemPath(inst string, i int) string {
	return fmt.Sprintf("%s[%d]", inst, i)
}
