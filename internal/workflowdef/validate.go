package workflowdef

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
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
	case SchemaVersionWorkflow, SchemaVersionChecks, SchemaVersionStoryBranch, SchemaVersion:
		v.flow()
	default:
		v.add("", IssueUnsupportedSchema, fmt.Sprintf("schema_version %d is not supported (use 1, 2, 3, 4 or 5)", def.SchemaVersion))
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

func (v *validator) addCheck(check string, code IssueCode, detail string) {
	v.issues = append(v.issues, Issue{Check: check, Code: code, Detail: detail})
}

// phases validates a v1 definition.
func (v *validator) phases() {
	d := v.def
	if len(d.Task) > 0 || len(d.Final) > 0 || len(d.Tools) > 0 {
		v.add("", IssueFieldNotInSchema, "task, final and tools belong to schema_version 2")
	}
	if d.Policy != "" || len(d.Checks) > 0 {
		v.add("", IssueFieldNotInSchema, "policy and checks belong to schema_version 3, 4 and 5")
	}
	if d.Gates != nil {
		v.add("", IssueFieldNotInSchema, "gates belong to schema_version 4 and 5")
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

// flow validates a v2, v3 or v4 definition.
func (v *validator) flow() {
	d := v.def
	if d.PhaseType != "" || len(d.Steps) > 0 {
		v.add("", IssueFieldNotInSchema, "phase_type and steps belong to schema_version 1; use task and final")
	}
	if len(d.Task) == 0 {
		v.add("", IssueNoSteps, "the task stage has no steps")
	}
	v.policyAndChecks()
	v.declare(d.Task, StageTask)
	v.declare(d.Final, StageFinal)
	v.tools()
	v.steps(d.Task, StageTask)
	v.steps(d.Final, StageFinal)
	if d.declaresChecks() {
		v.checkProducers()
	}
	v.gates()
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
	switch {
	case v.def.StoryBranchLifecycle():
		for kind, in := range terminalKinds {
			if in == stage {
				v.closesStage(steps, kind)
			}
		}
	case stage == StageFinal:
		v.closesStage(steps, KindIntegrate)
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
	v2 := v.def.SchemaVersion >= SchemaVersionWorkflow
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
		switch {
		case !v2:
			v.add(s.ID, IssueUnknownKind, "integrate belongs to schema_version 2 and 3")
		case v.def.StoryBranchLifecycle():
			v.add(s.ID, IssueIntegrateRemoved, "schema_version 4 and 5 do not integrate in the flow: the integration into the target branch is an explicit operation; end the final stage with finalize_story")
		case stage != StageFinal:
			v.add(s.ID, IssueMisplacedStep, "integrate only runs in the final stage")
		}
	case KindPublishTask, KindFinalizeStory:
		switch {
		case !v.def.StoryBranchLifecycle():
			v.add(s.ID, IssueUnknownKind, fmt.Sprintf("%s belongs to schema_version 4 and 5", s.Kind))
		case stage != terminalKinds[s.Kind]:
			v.add(s.ID, IssueMisplacedStep, fmt.Sprintf("%s only runs in the %s stage", s.Kind, terminalKinds[s.Kind]))
		}
		if s.When != "" {
			v.add(s.ID, IssueFieldNotForKind, fmt.Sprintf("when does not apply to %s steps: they always run", s.Kind))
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
	} else if _, _, err := ParseSkillRef(s.Prompt); err != nil {
		v.add(s.ID, IssueInvalidPrompt, err.Error())
	}
	switch s.Session {
	case "", SessionTask, sessionTaskLegacy, SessionNew:
	default:
		v.add(s.ID, IssueInvalidSession, fmt.Sprintf("session %q is not task or new", s.Session))
	}
	switch s.Output {
	case "", OutputFindings:
	default:
		v.add(s.ID, IssueInvalidOutput, fmt.Sprintf("output %q is not %q", s.Output, OutputFindings))
	}
	if s.Model != "" && len(s.ModelByComplexity) > 0 {
		v.add(s.ID, IssueInvalidModel, "model and model_by_complexity are mutually exclusive")
	}
	if s.Model != "" && !isTaskModel(s.Model) && !modelRE.MatchString(s.Model) {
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
		if !isTaskModel(m) && !modelRE.MatchString(m) {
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
	if s.Check != "" && !v.def.declaresChecks() {
		v.add(s.ID, IssueFieldNotInSchema, "check belongs to schema_version 3, 4 and 5")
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

// closesStage checks that a stage has at most one step of a kind that closes
// it (integrate, publish_task, finalize_story) and that nothing follows it. In
// v4 the closing step must also run after every other step of its stage, so
// no step works on a unit already published or an idea already finalized.
func (v *validator) closesStage(steps []Step, kind Kind) {
	var closing string
	for _, s := range steps {
		if s.Kind != kind {
			continue
		}
		if closing != "" {
			v.add(s.ID, IssueMisplacedStep, fmt.Sprintf("only one %s step is allowed (already %q)", kind, closing))
			continue
		}
		closing = s.ID
	}
	if closing == "" {
		return
	}
	for _, s := range steps {
		if slices.Contains(s.After, closing) {
			v.add(s.ID, IssueMisplacedStep, fmt.Sprintf("%q closes the %s; nothing can follow it", closing, kindAction[kind]))
		}
	}
	if kind == KindIntegrate {
		return
	}
	before := ancestors(steps, closing)
	for _, s := range steps {
		if s.ID != closing && s.Kind != kind && !before[s.ID] && !slices.Contains(s.After, closing) {
			v.add(closing, IssueTerminalNotLast, fmt.Sprintf("%q must run after %q: every step of the stage runs before %s", closing, s.ID, kind))
		}
	}
}

// kindAction names what each closing kind finishes, for the issues.
var kindAction = map[Kind]string{
	KindIntegrate:     "work by integrating it",
	KindPublishTask:   "task by publishing it into the story branch",
	KindFinalizeStory: "story by finalizing it",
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

// policyAndChecks validates the v3 and v4 declarations and rejects them in
// v2. How steps relate to checks is validated separately.
func (v *validator) policyAndChecks() {
	d := v.def
	if !d.declaresChecks() {
		if d.Policy != "" || len(d.Checks) > 0 {
			v.add("", IssueFieldNotInSchema, "policy and checks belong to schema_version 3, 4 and 5")
		}
		return
	}
	switch {
	case d.Policy == "":
		v.add("", IssueMissingPolicy, fmt.Sprintf("schema_version %d needs a policy", d.SchemaVersion))
	case !slices.Contains(Policies(), d.Policy):
		v.add("", IssueUnknownPolicy, fmt.Sprintf("policy %q is not one of %v", d.Policy, Policies()))
	}
	if d.Checks == nil {
		v.add("", IssueMissingChecks, fmt.Sprintf("schema_version %d needs checks (an empty object for none)", d.SchemaVersion))
	}
	for _, id := range sortedKeys(d.Checks) {
		c := d.Checks[id]
		bad := func(detail string) { v.addCheck(id, IssueInvalidCheck, detail) }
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
		if c.RequiredWhen != "" {
			if _, _, err := requiredWhen(c.RequiredWhen); err != nil {
				v.addCheck(id, IssueInvalidRequiredWhen, err.Error())
			}
		}
	}
}

// requiredWhen parses the predicate of a conditional check. Only what is
// known before running qualifies: risk:<level>, unit_risk:<level> and complexity:<level>.
func requiredWhen(p Predicate) (name, arg string, err error) {
	name, arg, err = ParsePredicate(p)
	if err != nil {
		return "", "", err
	}
	if name != predRisk && name != predUnitRisk && name != predComplexity {
		return "", "", fmt.Errorf("required_when %q is not known before running; use risk:<level>, unit_risk:<level> or complexity:<level>", p)
	}
	return name, arg, nil
}

// checkProducers validates how the steps of a v3 definition produce its
// checks: each check is produced by exactly one step of the right kind, in
// the stage of its scope; a required check cannot be skipped; the profile is
// covered; integrate waits for every required final check; and a step that
// modifies code in the final stage is checked afterwards.
func (v *validator) checkProducers() {
	d := v.def
	producer := map[string]Step{}
	for _, g := range d.stages() {
		for _, s := range g.steps {
			if s.Check == "" {
				continue
			}
			c, ok := d.Checks[s.Check]
			if !ok {
				v.issues = append(v.issues, Issue{StepID: s.ID, Check: s.Check, Code: IssueUnknownCheck,
					Detail: fmt.Sprintf("check %q is not declared in checks", s.Check)})
				continue
			}
			if first, dup := producer[s.Check]; dup {
				v.issues = append(v.issues, Issue{StepID: s.ID, Check: s.Check, Code: IssueCheckProducedTwice,
					Detail: fmt.Sprintf("check %q is already produced by %q", s.Check, first.ID)})
				continue
			}
			producer[s.Check] = s
			if g.name.Scope() != c.Scope && slices.Contains(CheckScopes, c.Scope) {
				v.issues = append(v.issues, Issue{StepID: s.ID, Check: s.Check, Code: IssueCheckWrongStage,
					Detail: fmt.Sprintf("check %q has scope %s but %q runs in the %s stage", s.Check, c.Scope, s.ID, g.name)})
			}
			if why := v.producerKind(s, c); why != "" {
				v.issues = append(v.issues, Issue{StepID: s.ID, Check: s.Check, Code: IssueCheckWrongKind, Detail: why})
			}
		}
	}

	for _, id := range sortedKeys(d.Checks) {
		c := d.Checks[id]
		s, ok := producer[id]
		if !ok {
			v.addCheck(id, IssueCheckNotProduced, fmt.Sprintf("no step produces check %q", id))
			continue
		}
		if c.Required != nil && *c.Required {
			if why := skippable(s, c); why != "" {
				v.issues = append(v.issues, Issue{StepID: s.ID, Check: id, Code: IssueCheckSkippable, Detail: why})
			}
		}
	}

	v.policyRequirements()
	v.integrateGated(producer)
	v.finalModifiers(producer)
}

// producerKind explains why s cannot produce c, or returns "". Reviews come
// from an agent whose output is findings; every other type from a tool that
// does not commit. A step that modifies code never produces a check.
func (v *validator) producerKind(s Step, c CheckDef) string {
	switch {
	case c.Type == CheckReview && (s.Kind != KindAgent || s.Output != OutputFindings):
		return fmt.Sprintf(`a review check is produced by an agent with "output": %q`, OutputFindings)
	case c.Type == CheckReview:
		return ""
	case s.Kind != KindTool:
		return fmt.Sprintf("a %s check is produced by a tool step, not by a %s step", c.Type, s.Kind)
	case v.def.Tools[s.Tool].Commit:
		return fmt.Sprintf("tool %q commits its changes: a step that modifies code cannot produce a check", s.Tool)
	}
	return ""
}

// skippable explains why the producer of a required check may not run, or
// returns "". Its "when" must be implied by the required_when of the check.
func skippable(s Step, c CheckDef) string {
	switch {
	case s.Optional:
		return fmt.Sprintf("%q is optional but produces a required check", s.ID)
	case s.When == PredPreviousFailed:
		return fmt.Sprintf("%q only runs after a failure but produces a required check", s.ID)
	case s.When == "", s.When == PredDependenciesDone, s.When == c.RequiredWhen:
		return ""
	case c.RequiredWhen == "":
		return fmt.Sprintf("%q runs only when %s but the check is always required", s.ID, s.When)
	}
	return fmt.Sprintf("%q runs only when %s but the check is required when %s", s.ID, s.When, c.RequiredWhen)
}

// unconditional reports whether c is required whatever the task.
func unconditional(c CheckDef) bool {
	return c.Required != nil && *c.Required && c.RequiredWhen == ""
}

// policyRequirements checks that every type the profile demands in a scope
// has a required, unconditional check.
func (v *validator) policyRequirements() {
	p, ok := ProfileFor(v.def.Policy)
	if !ok {
		return // reported by policyAndChecks
	}
	for _, scope := range CheckScopes {
		for _, typ := range p.Required(scope) {
			found := false
			for _, c := range v.def.Checks {
				if c.Type == typ && c.Scope == scope && unconditional(c) {
					found = true
					break
				}
			}
			if !found {
				v.add("", IssuePolicyRequirement, fmt.Sprintf("policy %s requires an unconditional, required %s check in the %s scope", p.Name, typ, scope))
			}
		}
	}
}

// integrateGated checks that integrate runs after every producer of a
// required final check.
func (v *validator) integrateGated(producer map[string]Step) {
	var integrate string
	for _, s := range v.def.Final {
		if s.Kind == KindIntegrate {
			integrate = s.ID
			break
		}
	}
	if integrate == "" {
		return
	}
	before := ancestors(v.def.Final, integrate)
	for _, id := range sortedKeys(v.def.Checks) {
		c := v.def.Checks[id]
		s, ok := producer[id]
		if !ok || c.Scope != ScopeFinal || c.Required == nil || !*c.Required || before[s.ID] {
			continue
		}
		if _, stage, _ := v.def.Step(s.ID); stage != StageFinal {
			continue // reported as check_wrong_stage
		}
		v.issues = append(v.issues, Issue{StepID: integrate, Check: id, Code: IssueIntegrateNotGated,
			Detail: fmt.Sprintf("%q must run after %q, which produces the required check %q", integrate, s.ID, id)})
	}
}

// finalModifiers checks that every step of the final stage that modifies
// code (an agent without findings, a tool that commits) is followed by
// required final checks of each type the profile demands per unit. A check
// conditional on the same predicate as the step covers it.
func (v *validator) finalModifiers(producer map[string]Step) {
	p, ok := ProfileFor(v.def.Policy)
	if !ok || len(p.Unit) == 0 {
		return
	}
	for _, s := range v.def.Final {
		modifies := (s.Kind == KindAgent && s.Output != OutputFindings) ||
			(s.Kind == KindTool && v.def.Tools[s.Tool].Commit)
		if !modifies {
			continue
		}
		var missing []string
		for _, typ := range p.Unit {
			covered := false
			for id, c := range v.def.Checks {
				prod, ok := producer[id]
				if !ok || c.Type != typ || c.Scope != ScopeFinal || c.Required == nil || !*c.Required {
					continue
				}
				if c.RequiredWhen != "" && c.RequiredWhen != s.When {
					continue
				}
				if ancestors(v.def.Final, prod.ID)[s.ID] {
					covered = true
					break
				}
			}
			if !covered {
				missing = append(missing, typ)
			}
		}
		if len(missing) > 0 {
			v.add(s.ID, IssueFinalModifierUnchecked, fmt.Sprintf("%q modifies the code in the final stage and is not followed by required final checks of type %s", s.ID, strings.Join(missing, ", ")))
		}
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ValidatePublishable is Validate plus what publishing a development flow
// demands: schema_version 3 or 4 and a profile that can be published (legacy
// is only derived). v1 and v2 definitions stay interpretable for the tasks
// that already pinned them, but they are never published again. v3 is still
// published because the tasks of the integrate lifecycle run it.
func ValidatePublishable(def Definition) error {
	var issues []Issue
	var verr *ValidationError
	if err := Validate(def); errors.As(err, &verr) {
		issues = verr.Issues
	} else if err != nil {
		return err
	}
	switch {
	case !def.declaresChecks():
		issues = append(issues, Issue{Code: IssueSchemaNotPublishable,
			Detail: fmt.Sprintf("schema_version %d is no longer published; migrate the flow to schema_version %d", def.SchemaVersion, SchemaVersion)})
	case def.Policy != "":
		if p, ok := ProfileFor(def.Policy); ok && !p.Publishable {
			issues = append(issues, Issue{Code: IssueSchemaNotPublishable,
				Detail: fmt.Sprintf("policy %s is only derived for existing tasks and cannot be published", def.Policy)})
		}
	}
	if len(issues) == 0 {
		return nil
	}
	return &ValidationError{Issues: issues}
}

func (v *validator) addGate(gate string, code IssueCode, detail string) {
	v.issues = append(v.issues, Issue{Gate: gate, Code: code, Detail: detail})
}

// gates validates the gates of a v4 definition and rejects them in v2 and
// v3. A declared gate lists its check_types, each a known type, once, with
// a check of the flow produced by some step; publish_task never runs a
// review again, and only publish_task may be skipped by urgency.
func (v *validator) gates() {
	d := v.def
	if d.Gates == nil {
		return
	}
	if !d.StoryBranchLifecycle() {
		v.add("", IssueFieldNotInSchema, "gates belong to schema_version 4 and 5")
		return
	}
	produced := map[string]bool{}
	for _, c := range d.CheckViews() {
		if c.StepID != "" {
			produced[c.Type] = true
		}
	}
	for _, name := range GateNames {
		g := d.Gates.gate(name)
		if g == nil {
			continue
		}
		if g.CheckTypes == nil {
			v.addGate(name, IssueInvalidGate, "check_types is mandatory (an empty list runs no check)")
		}
		seen := map[string]bool{}
		for _, typ := range g.CheckTypes {
			switch {
			case !slices.Contains(CheckTypes, typ):
				v.addGate(name, IssueInvalidGate, fmt.Sprintf("check type %q is not one of %v", typ, CheckTypes))
			case seen[typ]:
				v.addGate(name, IssueInvalidGate, fmt.Sprintf("check type %q is listed more than once", typ))
			case name == GatePublishTask && typ == CheckReview:
				v.addGate(name, IssueInvalidGate, "a review is never run again when a unit is published: its review runs in the unit")
			case !produced[typ]:
				v.addGate(name, IssueGateTypeNotProduced, fmt.Sprintf("no step of the flow produces a check of type %q", typ))
			}
			seen[typ] = true
		}
		if g.AllowUrgentSkip && name != GatePublishTask {
			v.addGate(name, IssueInvalidGate, "only the publish_task gate can be skipped by urgency")
		}
	}
}
