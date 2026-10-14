package workflow

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
)

var idRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// Validate checks schema version, phase type, step kinds, predicates,
// references, feedback targets, tools and the absence of cycles. It returns
// *ValidationError listing every problem.
func Validate(def Definition) error {
	v := &validator{def: def, owner: map[string]Stage{}}
	switch def.SchemaVersion {
	case SchemaVersionPhases:
		v.phases()
	case SchemaVersionFlow, SchemaVersion:
		v.flow()
	default:
		v.add("", IssueUnsupportedSchema, fmt.Sprintf("schema_version %d is not supported (use 1, 2 or 3)", def.SchemaVersion))
	}
	if len(v.issues) == 0 {
		return nil
	}
	return &ValidationError{Issues: v.issues}
}

type validator struct {
	def    Definition
	issues []Issue
	owner  map[string]Stage // step id -> stage that declares it
}

func (v *validator) add(stepID string, code IssueCode, detail string) {
	v.issues = append(v.issues, Issue{StepID: stepID, Code: code, Detail: detail})
}

func (v *validator) addTool(tool string, code IssueCode, detail string) {
	v.issues = append(v.issues, Issue{Tool: tool, Code: code, Detail: detail})
}

// phases validates a v1 definition.
func (v *validator) phases() {
	d := v.def
	if len(d.Unit) > 0 || len(d.Final) > 0 || len(d.Tools) > 0 {
		v.add("", IssueFieldNotInSchema, "unit, final and tools belong to schema_version 2")
	}
	if d.Policy != "" || len(d.Checks) > 0 {
		v.add("", IssueFieldNotInSchema, "policy and checks belong to schema_version 3")
	}
	if !slices.Contains(PhaseTypes, d.PhaseType) {
		v.add("", IssueUnknownPhaseType, fmt.Sprintf("phase_type %q", d.PhaseType))
	}
	if len(d.Steps) == 0 {
		v.add("", IssueNoSteps, "the workflow has no steps")
	}
	v.declare(d.Steps, "")
	v.steps(d.Steps, "")
}

// flow validates a v2 definition.
func (v *validator) flow() {
	d := v.def
	if d.PhaseType != "" || len(d.Steps) > 0 {
		v.add("", IssueFieldNotInSchema, "phase_type and steps belong to schema_version 1; use unit and final")
	}
	if len(d.Unit) == 0 {
		v.add("", IssueNoSteps, "the unit stage has no steps")
	}
	v.policyAndChecks()
	v.declare(d.Unit, StageUnit)
	v.declare(d.Final, StageFinal)
	v.tools()
	v.steps(d.Unit, StageUnit)
	v.steps(d.Final, StageFinal)
}

// declare registers the ids of a stage, reporting empty, malformed and
// duplicate ones (across stages too).
func (v *validator) declare(steps []Step, stage Stage) {
	for _, s := range steps {
		switch {
		case s.ID == "":
			v.add("", IssueMissingStepID, "a step has no id")
		case !idRE.MatchString(s.ID):
			v.add(s.ID, IssueInvalidStepID, "ids are lowercase letters, digits, - and _")
			fallthrough
		default:
			if _, dup := v.owner[s.ID]; dup {
				v.add(s.ID, IssueDuplicateStep, fmt.Sprintf("step %q is declared more than once", s.ID))
				continue
			}
			v.owner[s.ID] = stage
		}
	}
}

func (v *validator) steps(steps []Step, stage Stage) {
	byID := map[string]Step{}
	for _, s := range steps {
		if _, ok := byID[s.ID]; !ok {
			byID[s.ID] = s
		}
	}
	for _, s := range steps {
		v.step(s, stage)
		v.dependencies(s, stage)
	}
	for _, s := range steps {
		v.feedback(s, steps, byID)
	}
	v.cycles(steps)
	if stage == StageFinal {
		v.integrateLast(steps)
	}
}

func (v *validator) step(s Step, stage Stage) {
	if s.MaxAttempts < 0 {
		v.add(s.ID, IssueInvalidAttempts, "max_attempts cannot be negative")
	}
	if s.When != "" {
		if _, _, err := ParsePredicate(s.When); err != nil {
			v.add(s.ID, IssueUnknownPredicate, err.Error())
		}
	}
	v2 := v.def.SchemaVersion >= SchemaVersionFlow
	switch s.Kind {
	case KindAgent:
		if !v2 {
			if s.AgentType == "" {
				v.add(s.ID, IssueMissingAgentType, "an agent step needs agent_type")
			}
			break
		}
		v.agent(s)
	case KindTool:
		if s.Tool == "" {
			v.add(s.ID, IssueMissingTool, "a tool step needs tool")
		} else if v2 {
			if _, ok := v.def.Tools[s.Tool]; !ok {
				v.add(s.ID, IssueUnknownTool, fmt.Sprintf("tool %q is not defined in tools", s.Tool))
			}
		}
	case KindHuman:
	case KindIntegrate:
		if !v2 {
			v.add(s.ID, IssueUnknownKind, "integrate belongs to schema_version 2")
		} else if stage != StageFinal {
			v.add(s.ID, IssueMisplacedStep, "integrate only runs in the final stage")
		}
	default:
		v.add(s.ID, IssueUnknownKind, fmt.Sprintf("kind %q", s.Kind))
		return
	}
	v.fieldsForKind(s, v2)
}

func (v *validator) agent(s Step) {
	if s.Prompt == "" {
		v.add(s.ID, IssueMissingPrompt, "an agent step needs prompt as key@version")
	} else if _, _, err := ParsePromptRef(s.Prompt); err != nil {
		v.add(s.ID, IssueInvalidPrompt, err.Error())
	}
	switch s.Session {
	case "", SessionUnit, SessionNew:
	default:
		v.add(s.ID, IssueInvalidSession, fmt.Sprintf("session %q is not unit or new", s.Session))
	}
	switch s.Output {
	case "", OutputFindings:
	default:
		v.add(s.ID, IssueInvalidOutput, fmt.Sprintf("output %q is not %q", s.Output, OutputFindings))
	}
	if s.Model != "" && len(s.ModelByComplexity) > 0 {
		v.add(s.ID, IssueInvalidModel, "model and model_by_complexity are mutually exclusive")
	}
	if s.Model != "" && s.Model != ModelUnit && !modelRE.MatchString(s.Model) {
		v.add(s.ID, IssueInvalidModel, fmt.Sprintf("model %q is not a valid model name", s.Model))
	}
	keys := make([]string, 0, len(s.ModelByComplexity))
	for k := range s.ModelByComplexity {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		m := s.ModelByComplexity[k]
		if !slices.Contains(ComplexityLevels, k) {
			v.add(s.ID, IssueInvalidModel, fmt.Sprintf("model_by_complexity key %q is not one of %v", k, ComplexityLevels))
		}
		if m != ModelUnit && !modelRE.MatchString(m) {
			v.add(s.ID, IssueInvalidModel, fmt.Sprintf("model_by_complexity[%s] %q is not a valid model name", k, m))
		}
	}
	if s.OnFindings != nil && s.Output != OutputFindings {
		v.add(s.ID, IssueFeedbackWithoutOutput, `on_findings needs "output": "findings"`)
	}
}

// fieldsForKind rejects fields that the schema or the kind of the step does
// not use, so a definition never carries settings that would be ignored.
func (v *validator) fieldsForKind(s Step, v2 bool) {
	type field struct {
		name string
		set  bool
		// kinds that may use it; nil with v1 true means v1 only.
		kinds []Kind
		v1    bool
	}
	fields := []field{
		{"agent_type", s.AgentType != "", nil, true},
		{"inputs", len(s.Inputs) > 0, nil, true},
		{"outputs", len(s.Outputs) > 0, nil, true},
		{"prompt", s.Prompt != "", []Kind{KindAgent}, false},
		{"session", s.Session != "", []Kind{KindAgent}, false},
		{"output", s.Output != "", []Kind{KindAgent}, false},
		{"model", s.Model != "", []Kind{KindAgent}, false},
		{"model_by_complexity", len(s.ModelByComplexity) > 0, []Kind{KindAgent}, false},
		{"on_findings", s.OnFindings != nil, []Kind{KindAgent}, false},
		{"on_fail", s.OnFail != nil, []Kind{KindTool}, false},
		{"optional", s.Optional, []Kind{KindAgent, KindTool, KindHuman}, false},
	}
	if s.Check != "" && v.def.SchemaVersion != SchemaVersion {
		v.add(s.ID, IssueFieldNotInSchema, "check belongs to schema_version 3")
	}
	for _, f := range fields {
		if !f.set {
			continue
		}
		switch {
		case f.v1 && v2:
			v.add(s.ID, IssueFieldNotInSchema, f.name+" belongs to schema_version 1")
		case !f.v1 && !v2:
			v.add(s.ID, IssueFieldNotInSchema, f.name+" belongs to schema_version 2")
		case !f.v1 && !slices.Contains(f.kinds, s.Kind):
			v.add(s.ID, IssueFieldNotForKind, fmt.Sprintf("%s does not apply to %s steps", f.name, s.Kind))
		}
	}
}

// dependencies checks "after": known, not itself, in the same stage.
func (v *validator) dependencies(s Step, stage Stage) {
	for _, dep := range s.After {
		owner, known := v.owner[dep]
		switch {
		case dep == s.ID:
			v.add(s.ID, IssueSelfDependency, "a step cannot follow itself")
		case !known:
			v.add(s.ID, IssueUnknownDependency, fmt.Sprintf("unknown step %q", dep))
		case owner != stage:
			v.add(s.ID, IssueCrossStageDependency, fmt.Sprintf("%q belongs to the %s stage", dep, owner))
		}
	}
}

// feedback checks on_fail / on_findings: the target must be an agent that
// runs before the step in the same stage (an ancestor through "after"), the
// limit positive and the severities known.
func (v *validator) feedback(s Step, steps []Step, byID map[string]Step) {
	check := func(label, target string, attempts int) {
		if attempts <= 0 {
			v.add(s.ID, IssueInvalidAttempts, label+".max_attempts must be greater than 0")
		}
		if target == "" {
			v.add(s.ID, IssueMissingFeedbackTarget, label+".feedback_to is required")
			return
		}
		t, inStage := byID[target]
		if !inStage {
			if _, elsewhere := v.owner[target]; elsewhere {
				v.add(s.ID, IssueInvalidFeedbackTarget, fmt.Sprintf("%s.feedback_to %q is in another stage", label, target))
			} else {
				v.add(s.ID, IssueUnknownFeedbackTarget, fmt.Sprintf("%s.feedback_to %q does not exist", label, target))
			}
			return
		}
		if t.Kind != KindAgent {
			v.add(s.ID, IssueInvalidFeedbackTarget, fmt.Sprintf("%s.feedback_to %q is not an agent step", label, target))
			return
		}
		if !ancestors(steps, s.ID)[target] {
			v.add(s.ID, IssueInvalidFeedbackTarget, fmt.Sprintf("%s.feedback_to %q does not run before %q", label, target, s.ID))
		}
	}
	if s.OnFail != nil {
		check("on_fail", s.OnFail.FeedbackTo, s.OnFail.MaxAttempts)
	}
	if s.OnFindings != nil {
		check("on_findings", s.OnFindings.FeedbackTo, s.OnFindings.MaxAttempts)
		for _, sev := range s.OnFindings.Severity {
			if !slices.Contains(FindingSeverities, sev) {
				v.add(s.ID, IssueInvalidSeverity, fmt.Sprintf("severity %q is not one of %v", sev, FindingSeverities))
			}
		}
	}
}

// ancestors returns every step that must finish before id, following
// "after" transitively. Unknown ids and cycles are tolerated.
func ancestors(steps []Step, id string) map[string]bool {
	after := map[string][]string{}
	for _, s := range steps {
		if _, ok := after[s.ID]; !ok {
			after[s.ID] = s.After
		}
	}
	seen := map[string]bool{}
	var walk func(string)
	walk = func(cur string) {
		for _, dep := range after[cur] {
			if !seen[dep] {
				seen[dep] = true
				walk(dep)
			}
		}
	}
	walk(id)
	return seen
}

// cycles reports each step found to close a dependency cycle within a stage.
func (v *validator) cycles(steps []Step) {
	after := map[string][]string{}
	for _, s := range steps {
		if _, ok := after[s.ID]; !ok {
			after[s.ID] = s.After
		}
	}
	const (
		visiting = 1
		done     = 2
	)
	color := map[string]int{}
	reported := map[string]bool{}
	var visit func(id string)
	visit = func(id string) {
		color[id] = visiting
		for _, dep := range after[id] {
			if _, inStage := after[dep]; !inStage || dep == id {
				continue
			}
			switch color[dep] {
			case visiting:
				if !reported[dep] {
					reported[dep] = true
					v.add(dep, IssueCycle, fmt.Sprintf("%q and %q depend on each other", id, dep))
				}
			case 0:
				visit(dep)
			}
		}
		color[id] = done
	}
	for _, s := range steps {
		if color[s.ID] == 0 {
			visit(s.ID)
		}
	}
}

// integrateLast checks the final stage has at most one integrate step and
// that nothing follows it.
func (v *validator) integrateLast(steps []Step) {
	var integrate string
	for _, s := range steps {
		if s.Kind != KindIntegrate {
			continue
		}
		if integrate != "" {
			v.add(s.ID, IssueMisplacedStep, fmt.Sprintf("only one integrate step is allowed (already %q)", integrate))
			continue
		}
		integrate = s.ID
	}
	if integrate == "" {
		return
	}
	for _, s := range steps {
		if slices.Contains(s.After, integrate) {
			v.add(s.ID, IssueMisplacedStep, fmt.Sprintf("%q integrates the work; nothing can follow it", integrate))
		}
	}
}

func (v *validator) tools() {
	names := make([]string, 0, len(v.def.Tools))
	for n := range v.def.Tools {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		t := v.def.Tools[name]
		if !idRE.MatchString(name) {
			v.addTool(name, IssueInvalidTool, "tool names are lowercase letters, digits, - and _")
		}
		if _, err := t.Argv(); err != nil {
			v.addTool(name, IssueInvalidTool, "command: "+err.Error())
		}
		if t.Evaluator != "" && !slices.Contains(toolEvaluators, t.Evaluator) {
			v.addTool(name, IssueInvalidTool, fmt.Sprintf("evaluator %q is not one of %v", t.Evaluator, toolEvaluators))
		}
		if t.TimeoutSeconds < 0 {
			v.addTool(name, IssueInvalidTool, "timeout_seconds cannot be negative")
		}
	}
}

// policyAndChecks validates the v3 declarations and rejects them in v2. How
// steps relate to checks is validated separately.
func (v *validator) policyAndChecks() {
	d := v.def
	if d.SchemaVersion != SchemaVersion {
		if d.Policy != "" || len(d.Checks) > 0 {
			v.add("", IssueFieldNotInSchema, "policy and checks belong to schema_version 3")
		}
		return
	}
	switch {
	case d.Policy == "":
		v.add("", IssueMissingPolicy, "schema_version 3 needs a policy")
	case !slices.Contains(Policies(), d.Policy):
		v.add("", IssueUnknownPolicy, fmt.Sprintf("policy %q is not one of %v", d.Policy, Policies()))
	}
	if d.Checks == nil {
		v.add("", IssueMissingChecks, "schema_version 3 needs checks (an empty object for none)")
	}
	ids := make([]string, 0, len(d.Checks))
	for id := range d.Checks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		c := d.Checks[id]
		bad := func(detail string) {
			v.issues = append(v.issues, Issue{Check: id, Code: IssueInvalidCheck, Detail: detail})
		}
		if !idRE.MatchString(id) {
			bad("the id of a check must match " + idRE.String())
		}
		if !slices.Contains(CheckTypes, c.Type) {
			bad(fmt.Sprintf("type %q is not one of %v", c.Type, CheckTypes))
		}
		if !slices.Contains(CheckScopes, c.Scope) {
			bad(fmt.Sprintf("scope %q is not one of %v", c.Scope, CheckScopes))
		}
		if c.Required == nil {
			bad("required is mandatory")
		}
	}
}
