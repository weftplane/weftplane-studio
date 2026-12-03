// The write-time validation suite (design-studio §6.6): every rejection
// carries a catalog code and a JSON pointer to the offending node.
// Validation is total — an invalid workflow is refused before any
// controller exists to misinterpret it.
package workflows

import (
	"regexp"
	"time"
)

// Catalog codes, verbatim from the validation error catalog.
const (
	CodeWorkflowCycle              = "workflow-cycle"
	CodeWorkflowUnresolvedRef      = "workflow-unresolved-ref"
	CodeWorkflowDanglingDep        = "workflow-dangling-dep"
	CodeWorkflowForwardMapping     = "workflow-forward-mapping"
	CodeWorkflowMappingUnparseable = "workflow-mapping-unparseable"
	CodeWorkflowTimeoutOrdering    = "workflow-timeout-ordering"
	CodeWorkflowBudgetOrdering     = "workflow-budget-ordering"
	CodeWorkflowUnknownTrigger     = "workflow-unknown-trigger"
	CodeWorkflowApprovalOrphan     = "workflow-approval-orphan"
)

// EventCatalog is the C11 event types an event trigger may subscribe to.
func EventCatalog() []string {
	return append([]string(nil), eventCatalog...)
}

var eventCatalog = []string{
	"io.weftplane.artifact.published",
	"io.weftplane.release.reconciled",
	"io.weftplane.release.failed",
	"io.weftplane.policy.decided",
}

// CELCompiler reports whether a CEL expression compiles. The production
// wiring can supply the real CEL parser; the default ShallowCEL does
// structural checks only, which still catches the malformed-expression
// rejection class without a dependency this module cannot carry.
type CELCompiler interface {
	Compile(expr string) error
}

// Options tunes the validator; zero fields fall back to the defaults.
type Options struct {
	// CEL compiles mapping and filter expressions (nil → ShallowCEL).
	CEL CELCompiler
	// Events is the accepted trigger catalog (nil → EventCatalog()).
	Events []string
}

var digestShape = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

// stepsRef matches the `steps.<name>.output` data references a mapping
// may use. CEL identifiers cannot carry dashes, so hyphenated step
// names are unreachable from mappings by construction.
var stepsRef = regexp.MustCompile(`steps\.[A-Za-z_][A-Za-z0-9_]*\.output`)

// Validate runs the full suite over a parsed spec. It is pure: no
// store, no clock, no I/O.
func Validate(spec *Spec, o Options) []ValidationError {
	if spec == nil {
		return []ValidationError{{Code: CodeWorkflowInvalid, Pointer: "/spec",
			Message: "spec is required"}}
	}
	cel := o.CEL
	if cel == nil {
		cel = ShallowCEL{}
	}
	events := o.Events
	if events == nil {
		events = eventCatalog
	}
	var errs []ValidationError

	if len(spec.Steps) == 0 {
		errs = append(errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: "/spec/steps",
			Message: "a workflow needs at least one step"})
	}

	// Failure policy and workflow-level fields.
	switch spec.FailurePolicy {
	case "", "failFast", "continueOnStepFailure":
	default:
		errs = append(errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: "/spec/failurePolicy",
			Message: `failurePolicy must be "failFast" or "continueOnStepFailure"`})
	}
	var maxDuration time.Duration
	if spec.MaxDuration != "" {
		d, err := time.ParseDuration(spec.MaxDuration)
		if err != nil || d <= 0 {
			errs = append(errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: "/spec/maxDuration",
				Message: "maxDuration must be a positive duration"})
		} else {
			maxDuration = d
		}
	}
	validateBudgets(spec.Budgets, &errs)

	// Variables: named, typed, unique.
	names := map[string]int{}
	for i, v := range spec.Variables {
		base := arrayPtr("/spec/variables", i)
		if v.Name == "" {
			errs = append(errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: base + "/name",
				Message: "variable name is required"})
		} else if _, dup := names["var:"+v.Name]; dup {
			errs = append(errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: base + "/name",
				Message: "variable name is duplicated"})
		} else {
			names["var:"+v.Name] = i
		}
		switch v.Type {
		case "string", "json":
		default:
			errs = append(errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: base + "/type",
				Message: `variable type must be "string" or "json"`})
		}
	}

	// Steps: per-step structure, refs, retry, budget.
	stepIndex := map[string]int{}
	for i, s := range spec.Steps {
		base := arrayPtr("/spec/steps", i)
		if s.Name == "" {
			errs = append(errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: base + "/name",
				Message: "step name is required"})
		} else if _, dup := stepIndex[s.Name]; dup {
			errs = append(errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: base + "/name",
				Message: "step name is duplicated: dependsOn and mappings would be ambiguous"})
		} else {
			stepIndex[s.Name] = i
		}
		switch s.Type {
		case "agent":
			validateAgentRef(s.AgentRef, base, &errs)
		case "approval":
		default:
			errs = append(errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: base + "/type",
				Message: `step type must be "agent" or "approval"`})
		}
		switch s.OnFailure {
		case "", "fail", "continue":
		default:
			errs = append(errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: base + "/onFailure",
				Message: `onFailure must be "fail" or "continue"`})
		}
		for j, dep := range s.DependsOn {
			if dep == "" {
				errs = append(errs, ValidationError{Code: CodeWorkflowDanglingDep,
					Pointer: base + "/dependsOn/" + itoa(j), Message: "dependsOn entry names no step"})
			}
		}
		if s.Retry != nil && s.Retry.MaxAttempts < 1 && s.Retry.MaxAttempts != 0 {
			errs = append(errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: base + "/retry/maxAttempts",
				Message: "maxAttempts must be at least 1"})
		}
		if s.Retry != nil && s.Retry.Backoff != nil {
			validateDurationField(s.Retry.Backoff.Initial, base+"/retry/backoff/initial", &errs)
			validateDurationField(s.Retry.Backoff.Max, base+"/retry/backoff/max", &errs)
		}
		var stepTimeout time.Duration
		if s.Timeout != "" {
			d, err := time.ParseDuration(s.Timeout)
			if err != nil || d <= 0 {
				errs = append(errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: base + "/timeout",
					Message: "timeout must be a positive duration"})
			} else {
				stepTimeout = d
			}
		}
		if maxDuration > 0 && stepTimeout > maxDuration {
			errs = append(errs, ValidationError{Code: CodeWorkflowTimeoutOrdering, Pointer: base + "/timeout",
				Message: "step timeout exceeds the workflow maxDuration"})
		}
		if s.Budget != nil && s.Budget.TokenCap != nil && *s.Budget.TokenCap < 1 {
			errs = append(errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: base + "/budget/tokenCap",
				Message: "tokenCap must be a positive integer"})
		}
		// Ordering: a step's cap may not exceed the workflow's.
		if s.Budget != nil && s.Budget.TokenCap != nil &&
			spec.Budgets != nil && spec.Budgets.TokenCap != nil &&
			*s.Budget.TokenCap > *spec.Budgets.TokenCap {
			errs = append(errs, ValidationError{Code: CodeWorkflowBudgetOrdering, Pointer: base + "/budget/tokenCap",
				Message: "step tokenCap exceeds the workflow budgets.tokenCap"})
		}
	}

	// Graph checks only mean anything once names are unique and deps
	// resolve; structural errors above already sink the draft.
	structural := false
	for _, e := range errs {
		if e.Code != CodeWorkflowInvalid {
			continue
		}
		structural = true
		break
	}
	if !structural {
		errs = append(errs, validateGraph(spec, stepIndex)...)
		errs = append(errs, validateMappings(spec, stepIndex, cel)...)
	}

	// Triggers against the event catalog and the CEL envelope.
	for i, t := range spec.Triggers {
		base := arrayPtr("/spec/triggers", i)
		switch t.Type {
		case "manual":
		case "event":
			if t.Ref == "" {
				errs = append(errs, ValidationError{Code: CodeWorkflowUnknownTrigger, Pointer: base + "/ref",
					Message: "event trigger requires a ref"})
			} else if !knownEvent(events, t.Ref) {
				errs = append(errs, ValidationError{Code: CodeWorkflowUnknownTrigger, Pointer: base + "/ref",
					Message: "ref is not in the event-type catalog"})
			}
			if t.Filter != "" {
				if err := cel.Compile(t.Filter); err != nil {
					errs = append(errs, ValidationError{Code: CodeWorkflowUnknownTrigger, Pointer: base + "/filter",
						Message: "filter does not compile against the event envelope: " + err.Error()})
				}
			}
		default:
			errs = append(errs, ValidationError{Code: CodeWorkflowUnknownTrigger, Pointer: base + "/type",
				Message: `trigger type must be "manual" or "event"`})
		}
	}

	// Approval gates: a terminal gate under failFast can never affect
	// the outcome (empty failurePolicy defaults to failFast).
	if spec.FailurePolicy == "" || spec.FailurePolicy == "failFast" {
		dependents := map[string]bool{}
		for _, s := range spec.Steps {
			for _, dep := range s.DependsOn {
				dependents[dep] = true
			}
		}
		for i, s := range spec.Steps {
			if s.Type == "approval" && !dependents[s.Name] {
				errs = append(errs, ValidationError{Code: CodeWorkflowApprovalOrphan,
					Pointer: arrayPtr("/spec/steps", i),
					Message: "approval step is terminal under failFast: the gate can never affect the outcome"})
			}
		}
	}
	return errs
}

func validateAgentRef(ref *AgentRef, base string, errs *[]ValidationError) {
	if ref == nil {
		*errs = append(*errs, ValidationError{Code: CodeWorkflowUnresolvedRef, Pointer: base + "/agentRef",
			Message: "agent step requires an agentRef with a sha256 digest pin"})
		return
	}
	switch ref.Kind {
	case "agent", "subAgent":
	default:
		*errs = append(*errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: base + "/agentRef/kind",
			Message: `agentRef kind must be "agent" or "subAgent"`})
	}
	if ref.Name == "" {
		*errs = append(*errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: base + "/agentRef/name",
			Message: "agentRef name is required"})
	}
	switch {
	case ref.Digest == "":
		*errs = append(*errs, ValidationError{Code: CodeWorkflowUnresolvedRef, Pointer: base + "/agentRef/digest",
			Message: "agentRef digest is missing: the pin is mandatory"})
	case !digestShape.MatchString(ref.Digest):
		*errs = append(*errs, ValidationError{Code: CodeWorkflowUnresolvedRef, Pointer: base + "/agentRef/digest",
			Message: "agentRef digest must be a sha256:… pin, not a floating tag"})
	}
}

func validateBudgets(b *Budgets, errs *[]ValidationError) {
	if b == nil {
		return
	}
	if b.TokenCap != nil && *b.TokenCap < 1 {
		*errs = append(*errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: "/spec/budgets/tokenCap",
			Message: "tokenCap must be a positive integer"})
	}
	if b.CostCapMicros != nil && *b.CostCapMicros < 1 {
		*errs = append(*errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: "/spec/budgets/costCapMicros",
			Message: "costCapMicros must be a positive integer"})
	}
}

func validateDurationField(v, pointer string, errs *[]ValidationError) {
	if v == "" {
		return
	}
	if d, err := time.ParseDuration(v); err != nil || d <= 0 {
		*errs = append(*errs, ValidationError{Code: CodeWorkflowInvalid, Pointer: pointer,
			Message: "must be a positive duration"})
	}
}

// validateGraph rejects cycles and dangling dependsOn names.
func validateGraph(spec *Spec, stepIndex map[string]int) []ValidationError {
	var errs []ValidationError
	for i, s := range spec.Steps {
		for j, dep := range s.DependsOn {
			if dep != "" {
				if _, ok := stepIndex[dep]; !ok {
					errs = append(errs, ValidationError{Code: CodeWorkflowDanglingDep,
						Pointer: arrayPtr("/spec/steps", i) + "/dependsOn/" + itoa(j),
						Message: "dependsOn names a step that does not exist: " + dep})
				}
			}
		}
	}
	if len(errs) > 0 {
		return errs
	}
	// Depth-first search; a gray hit is a back edge into the cycle.
	const (
		white = 0
		gray  = 1
		black = 2
	)
	color := make([]int, len(spec.Steps))
	var visit func(i int) (int, bool)
	visit = func(i int) (int, bool) {
		color[i] = gray
		for _, dep := range spec.Steps[i].DependsOn {
			d, ok := stepIndex[dep]
			if !ok {
				continue
			}
			switch color[d] {
			case gray:
				return d, true
			case white:
				if _, cyc := visit(d); cyc {
					return d, true
				}
			}
		}
		color[i] = black
		return 0, false
	}
	for i := range spec.Steps {
		if color[i] != white {
			continue
		}
		if _, cyc := visit(i); cyc {
			return append(errs, ValidationError{Code: CodeWorkflowCycle,
				Pointer: arrayPtr("/spec/steps", i) + "/dependsOn",
				Message: "dependsOn graph has a cycle through " + spec.Steps[i].Name})
		}
	}
	return errs
}

// ancestors computes the transitive dependsOn closure of step i.
func ancestors(spec *Spec, stepIndex map[string]int, i int) map[string]bool {
	seen := map[string]bool{}
	var walk func(name string)
	walk = func(name string) {
		d, ok := stepIndex[name]
		if !ok || seen[name] {
			return
		}
		seen[name] = true
		for _, dep := range spec.Steps[d].DependsOn {
			walk(dep)
		}
	}
	for _, dep := range spec.Steps[i].DependsOn {
		walk(dep)
	}
	return seen
}

// validateMappings compiles every mapping and rejects input mappings
// that read a step that is not an ancestor.
func validateMappings(spec *Spec, stepIndex map[string]int, cel CELCompiler) []ValidationError {
	var errs []ValidationError
	for i, s := range spec.Steps {
		base := arrayPtr("/spec/steps", i)
		for key, expr := range s.InputMapping {
			ptr := base + "/inputMapping/" + escapeToken(key)
			if err := cel.Compile(expr); err != nil {
				errs = append(errs, ValidationError{Code: CodeWorkflowMappingUnparseable, Pointer: ptr,
					Message: "input mapping does not compile: " + err.Error()})
				continue
			}
			for _, ref := range stepsRef.FindAllString(expr, -1) {
				name := ref[len("steps.") : len(ref)-len(".output")]
				if _, ok := stepIndex[name]; !ok {
					errs = append(errs, ValidationError{Code: CodeWorkflowForwardMapping, Pointer: ptr,
						Message: "input mapping references steps." + name + ", which does not exist"})
					continue
				}
				if !ancestors(spec, stepIndex, i)[name] {
					errs = append(errs, ValidationError{Code: CodeWorkflowForwardMapping, Pointer: ptr,
						Message: "input mapping references steps." + name + ".output, which is not an ancestor of this step"})
				}
			}
		}
		for key, expr := range s.OutputMapping {
			ptr := base + "/outputMapping/" + escapeToken(key)
			if err := cel.Compile(expr); err != nil {
				errs = append(errs, ValidationError{Code: CodeWorkflowMappingUnparseable, Pointer: ptr,
					Message: "output mapping does not compile: " + err.Error()})
			}
		}
	}
	return errs
}

func knownEvent(catalog []string, ref string) bool {
	for _, e := range catalog {
		if e == ref {
			return true
		}
	}
	return false
}
