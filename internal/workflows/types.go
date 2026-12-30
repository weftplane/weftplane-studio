// The AgentWorkflow document: a strict decode of the openapi
// WorkflowDraft spec plus the draft envelope. Every level rejects
// unknown fields — a typo'd key must not silently disable a control
// the author believed they had set.
package workflows

import (
	"bytes"
	"encoding/json"
	"fmt"

	"go.yaml.in/yaml/v3"
)

// Spec is the AgentWorkflow body under WorkflowDraft.spec.
type Spec struct {
	Variables     []Variable `json:"variables,omitempty"`
	Steps         []Step     `json:"steps"`
	Triggers      []Trigger  `json:"triggers,omitempty"`
	FailurePolicy string     `json:"failurePolicy,omitempty"`
	MaxDuration   string     `json:"maxDuration,omitempty"`
	Budgets       *Budgets   `json:"budgets,omitempty"`
}

type Variable struct {
	Name string `json:"name"`
	Type string `json:"type"` // string | json
}

type Step struct {
	Name          string            `json:"name"`
	Type          string            `json:"type"` // agent | approval
	AgentRef      *AgentRef         `json:"agentRef,omitempty"`
	DependsOn     []string          `json:"dependsOn,omitempty"`
	InputMapping  map[string]string `json:"inputMapping,omitempty"`
	OutputMapping map[string]string `json:"outputMapping,omitempty"`
	Retry         *Retry            `json:"retry,omitempty"`
	Timeout       string            `json:"timeout,omitempty"`
	Budget        *StepBudget       `json:"budget,omitempty"`
	OnFailure     string            `json:"onFailure,omitempty"` // fail | continue
}

type AgentRef struct {
	Kind   string `json:"kind"` // agent | subAgent
	Name   string `json:"name"`
	Digest string `json:"digest"` // mandatory sha256 pin
}

type Retry struct {
	MaxAttempts int      `json:"maxAttempts,omitempty"`
	Backoff     *Backoff `json:"backoff,omitempty"`
}

type Backoff struct {
	Initial string `json:"initial,omitempty"`
	Max     string `json:"max,omitempty"`
}

// StepBudget is the per-step attribution cap; pointer fields keep an
// explicit zero distinguishable from an unset cap.
type StepBudget struct {
	TokenCap *int64 `json:"tokenCap,omitempty"`
}

type Trigger struct {
	Type   string `json:"type"` // manual | event
	Ref    string `json:"ref,omitempty"`
	Filter string `json:"filter,omitempty"`
}

type Budgets struct {
	TokenCap      *int64 `json:"tokenCap,omitempty"`
	CostCapMicros *int64 `json:"costCapMicros,omitempty"`
	Currency      string `json:"currency,omitempty"`
}

// ValidationError is one rejection: a catalog code (or workflow-invalid
// for structural violations outside the catalog), a JSON pointer to the
// offending node, and a human message.
type ValidationError struct {
	Code    string `json:"code"`
	Pointer string `json:"pointer"`
	Message string `json:"message"`
}

func (e ValidationError) Error() string {
	return fmt.Sprintf("%s at %s: %s", e.Code, e.Pointer, e.Message)
}

// CodeWorkflowInvalid marks structural violations outside the §6.6
// catalog; the catalog codes are carried verbatim otherwise.
const CodeWorkflowInvalid = "workflow-invalid"

// Draft is the WorkflowDraft envelope: name and spec are required; the
// server-assigned fields are tolerated on input for editor round-trips
// but never taken from the client. RawSpec keeps the author's verbatim
// spec bytes for storage; Spec is the parsed form for validation and
// hashing.
type Draft struct {
	Name    string
	Spec    *Spec
	RawSpec []byte
}

var draftKeys = map[string]bool{
	"id": true, "workspace_id": true, "name": true, "revision": true,
	"revisionHash": true, "spec": true, "created_at": true, "updated_at": true,
}

// ParseDraft strictly decodes a WorkflowDraft request body. Structural
// problems come back as workflow-invalid errors pointing at the
// envelope node; semantic validation lives in Validate.
func ParseDraft(raw []byte) (*Draft, []ValidationError) {
	raw = yamlToJSON(raw)
	obj, ok := decodeObject(raw, "")
	if !ok {
		return nil, []ValidationError{{Code: CodeWorkflowInvalid, Pointer: "",
			Message: "workflow draft must be a JSON object"}}
	}
	var errs []ValidationError
	rejectUnknown(obj, draftKeys, "", &errs)

	d := &Draft{}
	if v, ok := obj["name"]; ok {
		if s, ok := decodeString(v); ok {
			d.Name = s
		} else {
			errs = append(errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: "/name",
				Message: "name must be a string"})
		}
	}
	if d.Name == "" {
		errs = append(errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: "/name",
			Message: "name is required"})
	}
	if v, ok := obj["spec"]; ok {
		spec, specErrs := ParseSpec(v)
		d.Spec = spec
		d.RawSpec = v
		errs = append(errs, specErrs...)
	} else {
		errs = append(errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: "/spec",
			Message: "spec is required"})
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return d, nil
}

// yamlToJSON accepts the design's YAML authoring surface while keeping the
// strict JSON decoder as the single validator; JSON bodies pass through
// untouched so their error messages are unchanged.
func yamlToJSON(raw []byte) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		return trimmed
	}
	var v any
	if err := yaml.Unmarshal(trimmed, &v); err != nil {
		return trimmed
	}
	out, err := json.Marshal(v)
	if err != nil {
		return trimmed
	}
	return out
}

var specKeys = map[string]bool{
	"variables": true, "steps": true, "triggers": true,
	"failurePolicy": true, "maxDuration": true, "budgets": true,
}

// ParseSpec strictly decodes the spec object. It returns a non-nil spec
// even alongside errors when the shape allows the semantic validator to
// say more; the caller treats any error as fatal.
func ParseSpec(raw json.RawMessage) (*Spec, []ValidationError) {
	obj, ok := decodeObject(raw, "/spec")
	if !ok {
		return nil, []ValidationError{{Code: CodeWorkflowInvalid, Pointer: "/spec",
			Message: "spec must be a JSON object"}}
	}
	var errs []ValidationError
	rejectUnknown(obj, specKeys, "/spec", &errs)

	spec := &Spec{}
	if v, ok := obj["variables"]; ok && string(v) != "null" {
		spec.Variables = decodeVariables(v, &errs)
	}
	if v, ok := obj["steps"]; ok && string(v) != "null" {
		spec.Steps = decodeSteps(v, &errs)
	}
	if v, ok := obj["triggers"]; ok && string(v) != "null" {
		spec.Triggers = decodeTriggers(v, &errs)
	}
	if v, ok := obj["failurePolicy"]; ok {
		if s, ok := decodeString(v); ok {
			spec.FailurePolicy = s
		} else {
			errs = append(errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: "/spec/failurePolicy",
				Message: "failurePolicy must be a string"})
		}
	}
	if v, ok := obj["maxDuration"]; ok {
		if s, ok := decodeString(v); ok {
			spec.MaxDuration = s
		} else {
			errs = append(errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: "/spec/maxDuration",
				Message: "maxDuration must be a duration string"})
		}
	}
	if v, ok := obj["budgets"]; ok && string(v) != "null" {
		spec.Budgets = decodeBudgets(v, &errs)
	}
	return spec, errs
}

func decodeVariables(raw json.RawMessage, errs *[]ValidationError) []Variable {
	arr, ok := decodeArray(raw, "/spec/variables", errs)
	if !ok {
		return nil
	}
	out := make([]Variable, 0, len(arr))
	for i, v := range arr {
		obj, ok := decodeObject(v, arrayPtr("/spec/variables", i))
		if !ok {
			continue
		}
		rejectUnknown(obj, map[string]bool{"name": true, "type": true}, arrayPtr("/spec/variables", i), errs)
		var item Variable
		if x, ok := obj["name"]; ok {
			if s, ok := decodeString(x); ok {
				item.Name = s
			} else {
				*errs = append(*errs, ValidationError{Code: CodeWorkflowInvalid,
					Pointer: arrayPtr("/spec/variables", i) + "/name", Message: "name must be a string"})
			}
		}
		if x, ok := obj["type"]; ok {
			if s, ok := decodeString(x); ok {
				item.Type = s
			} else {
				*errs = append(*errs, ValidationError{Code: CodeWorkflowInvalid,
					Pointer: arrayPtr("/spec/variables", i) + "/type", Message: "type must be a string"})
			}
		}
		out = append(out, item)
	}
	return out
}

func decodeSteps(raw json.RawMessage, errs *[]ValidationError) []Step {
	arr, ok := decodeArray(raw, "/spec/steps", errs)
	if !ok {
		return nil
	}
	out := make([]Step, 0, len(arr))
	for i, v := range arr {
		base := arrayPtr("/spec/steps", i)
		obj, ok := decodeObject(v, base)
		if !ok {
			continue
		}
		rejectUnknown(obj, stepKeys, base, errs)
		var step Step
		if x, ok := obj["name"]; ok {
			step.Name, _ = decodeString(x)
		}
		if x, ok := obj["type"]; ok {
			step.Type, _ = decodeString(x)
		}
		if x, ok := obj["agentRef"]; ok && string(x) != "null" {
			ref, refOK := decodeObject(x, base+"/agentRef")
			if refOK {
				rejectUnknown(ref, map[string]bool{"kind": true, "name": true, "digest": true}, base+"/agentRef", errs)
				step.AgentRef = &AgentRef{}
				if y, ok := ref["kind"]; ok {
					step.AgentRef.Kind, _ = decodeString(y)
				}
				if y, ok := ref["name"]; ok {
					step.AgentRef.Name, _ = decodeString(y)
				}
				if y, ok := ref["digest"]; ok {
					step.AgentRef.Digest, _ = decodeString(y)
				}
			}
		}
		if x, ok := obj["dependsOn"]; ok && string(x) != "null" {
			if arr2, ok := decodeArray(x, base+"/dependsOn", errs); ok {
				step.DependsOn = make([]string, 0, len(arr2))
				for j, d := range arr2 {
					if s, ok := decodeString(d); ok {
						step.DependsOn = append(step.DependsOn, s)
					} else {
						*errs = append(*errs, ValidationError{Code: CodeWorkflowInvalid,
							Pointer: base + "/dependsOn/" + itoa(j), Message: "dependsOn entries must be strings"})
					}
				}
			}
		}
		if x, ok := obj["inputMapping"]; ok && string(x) != "null" {
			step.InputMapping = decodeMapping(x, base+"/inputMapping", errs)
		}
		if x, ok := obj["outputMapping"]; ok && string(x) != "null" {
			step.OutputMapping = decodeMapping(x, base+"/outputMapping", errs)
		}
		if x, ok := obj["retry"]; ok && string(x) != "null" {
			if robj, ok := decodeObject(x, base+"/retry"); ok {
				rejectUnknown(robj, map[string]bool{"maxAttempts": true, "backoff": true}, base+"/retry", errs)
				step.Retry = &Retry{}
				if y, ok := robj["maxAttempts"]; ok {
					if n, ok := decodeInt(y); ok {
						step.Retry.MaxAttempts = n
					} else {
						*errs = append(*errs, ValidationError{Code: CodeWorkflowInvalid,
							Pointer: base + "/retry/maxAttempts", Message: "maxAttempts must be an integer"})
					}
				}
				if y, ok := robj["backoff"]; ok && string(y) != "null" {
					if bobj, ok := decodeObject(y, base+"/retry/backoff"); ok {
						rejectUnknown(bobj, map[string]bool{"initial": true, "max": true}, base+"/retry/backoff", errs)
						step.Retry.Backoff = &Backoff{}
						if z, ok := bobj["initial"]; ok {
							step.Retry.Backoff.Initial, _ = decodeString(z)
						}
						if z, ok := bobj["max"]; ok {
							step.Retry.Backoff.Max, _ = decodeString(z)
						}
					}
				}
			}
		}
		if x, ok := obj["timeout"]; ok {
			if s, ok := decodeString(x); ok {
				step.Timeout = s
			} else {
				*errs = append(*errs, ValidationError{Code: CodeWorkflowInvalid,
					Pointer: base + "/timeout", Message: "timeout must be a duration string"})
			}
		}
		if x, ok := obj["budget"]; ok && string(x) != "null" {
			if bobj, ok := decodeObject(x, base+"/budget"); ok {
				rejectUnknown(bobj, map[string]bool{"tokenCap": true}, base+"/budget", errs)
				step.Budget = &StepBudget{}
				if y, ok := bobj["tokenCap"]; ok {
					if n, ok := decodeInt64(y); ok {
						step.Budget.TokenCap = &n
					} else {
						*errs = append(*errs, ValidationError{Code: CodeWorkflowInvalid,
							Pointer: base + "/budget/tokenCap", Message: "tokenCap must be an integer"})
					}
				}
			}
		}
		if x, ok := obj["onFailure"]; ok {
			if s, ok := decodeString(x); ok {
				step.OnFailure = s
			} else {
				*errs = append(*errs, ValidationError{Code: CodeWorkflowInvalid,
					Pointer: base + "/onFailure", Message: "onFailure must be a string"})
			}
		}
		out = append(out, step)
	}
	return out
}

var stepKeys = map[string]bool{
	"name": true, "type": true, "agentRef": true, "dependsOn": true,
	"inputMapping": true, "outputMapping": true, "retry": true,
	"timeout": true, "budget": true, "onFailure": true,
}

func decodeTriggers(raw json.RawMessage, errs *[]ValidationError) []Trigger {
	arr, ok := decodeArray(raw, "/spec/triggers", errs)
	if !ok {
		return nil
	}
	out := make([]Trigger, 0, len(arr))
	for i, v := range arr {
		base := arrayPtr("/spec/triggers", i)
		obj, ok := decodeObject(v, base)
		if !ok {
			continue
		}
		rejectUnknown(obj, map[string]bool{"type": true, "ref": true, "filter": true}, base, errs)
		var t Trigger
		if x, ok := obj["type"]; ok {
			t.Type, _ = decodeString(x)
		}
		if x, ok := obj["ref"]; ok {
			t.Ref, _ = decodeString(x)
		}
		if x, ok := obj["filter"]; ok {
			t.Filter, _ = decodeString(x)
		}
		out = append(out, t)
	}
	return out
}

func decodeBudgets(raw json.RawMessage, errs *[]ValidationError) *Budgets {
	obj, ok := decodeObject(raw, "/spec/budgets")
	if !ok {
		*errs = append(*errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: "/spec/budgets",
			Message: "budgets must be an object"})
		return nil
	}
	rejectUnknown(obj, map[string]bool{"tokenCap": true, "costCapMicros": true, "currency": true},
		"/spec/budgets", errs)
	b := &Budgets{}
	if x, ok := obj["tokenCap"]; ok && string(x) != "null" {
		if n, ok := decodeInt64(x); ok {
			b.TokenCap = &n
		} else {
			*errs = append(*errs, ValidationError{Code: CodeWorkflowInvalid,
				Pointer: "/spec/budgets/tokenCap", Message: "tokenCap must be an integer"})
		}
	}
	if x, ok := obj["costCapMicros"]; ok && string(x) != "null" {
		if n, ok := decodeInt64(x); ok {
			b.CostCapMicros = &n
		} else {
			*errs = append(*errs, ValidationError{Code: CodeWorkflowInvalid,
				Pointer: "/spec/budgets/costCapMicros", Message: "costCapMicros must be an integer"})
		}
	}
	if x, ok := obj["currency"]; ok {
		b.Currency, _ = decodeString(x)
	}
	return b
}

// decodeMapping decodes an additionalProperties: {type: string} object.
func decodeMapping(raw json.RawMessage, pointer string, errs *[]ValidationError) map[string]string {
	obj, ok := decodeObject(raw, pointer)
	if !ok {
		*errs = append(*errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: pointer,
			Message: "mapping must be an object of strings"})
		return nil
	}
	out := make(map[string]string, len(obj))
	for k, v := range obj {
		s, ok := decodeString(v)
		if !ok {
			*errs = append(*errs, ValidationError{Code: CodeWorkflowInvalid,
				Pointer: pointer + "/" + escapeToken(k), Message: "mapping values must be strings"})
			continue
		}
		out[k] = s
	}
	return out
}

// --- small strict-decode helpers ---

func decodeObject(raw json.RawMessage, pointer string) (map[string]json.RawMessage, bool) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		if pointer != "" {
			// Callers that need the failure recorded append it themselves.
			_ = pointer
		}
		return nil, false
	}
	return obj, true
}

func decodeArray(raw json.RawMessage, pointer string, errs *[]ValidationError) ([]json.RawMessage, bool) {
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err != nil {
		*errs = append(*errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: pointer,
			Message: "must be an array"})
		return nil, false
	}
	return arr, true
}

func rejectUnknown(obj map[string]json.RawMessage, allowed map[string]bool, base string, errs *[]ValidationError) {
	for k := range obj {
		if !allowed[k] {
			*errs = append(*errs, ValidationError{Code: CodeWorkflowInvalid,
				Pointer: base + "/" + escapeToken(k), Message: "unknown field"})
		}
	}
}

func decodeString(raw json.RawMessage) (string, bool) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false
	}
	return s, true
}

func decodeInt(raw json.RawMessage) (int, bool) {
	n, ok := decodeInt64(raw)
	return int(n), ok
}

func decodeInt64(raw json.RawMessage) (int64, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var n json.Number
	if err := dec.Decode(&n); err != nil {
		return 0, false
	}
	v, err := n.Int64()
	if err != nil {
		return 0, false
	}
	return v, true
}

func arrayPtr(base string, i int) string {
	return base + "/" + itoa(i)
}

func itoa(i int) string {
	return fmt.Sprintf("%d", i)
}

// escapeToken renders a key as a JSON-pointer token (~ and / escaped).
func escapeToken(k string) string {
	out := make([]byte, 0, len(k))
	for i := 0; i < len(k); i++ {
		switch c := k[i]; c {
		case '~':
			out = append(out, '~', '0')
		case '/':
			out = append(out, '~', '1')
		default:
			out = append(out, c)
		}
	}
	return string(out)
}
