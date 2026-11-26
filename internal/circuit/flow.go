package circuit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// flowRun is the flow a task runs, ready to interpret: the definition, the
// tools as runner specs, the pinned prompts and the checks its steps
// produce. It is derived from the request, so it is rebuilt on restore; the
// progress lives in view.Flow and the evidence in view.Checks.
type flowRun struct {
	def     workflowdef.Definition
	tools   map[string]contracts.ToolSpec
	prompts map[string]contracts.PinnedPrompt // ref -> prompt
	resume  map[string]contracts.PinnedPrompt // ref of a step prompt -> its resume prompt
	// checks maps each step that produces a quality check to the check.
	checks map[string]workflowdef.CheckView
	// hashes are the ConfigHash of every check: its evidence is current
	// only under the configuration it was produced with.
	hashes map[string]string
	// correctors are the agent steps that receive feedback: the code they
	// change is bounded by the corrections, not by passes.
	correctors map[string]bool
	// testCommand is the command of the first test check of the unit
	// stage, as told to the agents.
	testCommand []string
}

// feedback sends the failure of a tool, or the findings of an adversary,
// back to the session of an agent step.
type feedback struct {
	from         string
	max          int
	testedCommit string
	diagnostics  string
	findings     string
	humanNote    string // instruction supplied when retrying a correction limit
	// answers or decision resume the session of an agent that stopped
	// with needs_human (from is then "human").
	answers  string
	decision string
}

// reply is the response of a person to the agent, "" for a correction.
func (fb *feedback) reply() string {
	if fb == nil {
		return ""
	}
	return fb.answers + fb.decision
}

// newFlowRun builds the flow of a request: the pinned flow, or the built-in
// one (implement, TestCommand with corrections, integrate). A new task runs
// a schema v3 flow that could be published, or a schema v4 one when it has a
// branch per idea; on restore, the v2 flows of the tasks created before v3
// run on with the derived legacy policy. A task with a branch per idea
// publishes each unit at the end of its stage (implicitPublish) and
// finalizes the idea at the end of the final one (implicitFinalize).
func newFlowRun(req contracts.CreateExecutionRequest, maxCorrections int, restore bool) (*flowRun, error) {
	if req.Flow == nil {
		return builtinFlow(req, maxCorrections), nil
	}
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("%w: flow %s@%d: %s", ErrInvalid, req.Flow.Name, req.Flow.Version, fmt.Sprintf(format, args...))
	}
	def, err := workflowdef.Parse(req.Flow.Definition)
	if err != nil {
		return nil, invalid("%v", err)
	}
	validate := workflowdef.ValidatePublishable
	switch {
	case def.StoryBranchLifecycle():
		if contracts.EffectiveLifecycle(req.Lifecycle) != contracts.LifecycleStoryBranchV1 {
			return nil, invalid("schema_version %d flows run with the %s lifecycle: the task integrates by itself", def.SchemaVersion, contracts.LifecycleStoryBranchV1)
		}
	case restore && (def.SchemaVersion == workflowdef.SchemaVersionChecks || def.SchemaVersion == workflowdef.SchemaVersionWorkflow):
		validate = workflowdef.Validate
	case def.SchemaVersion == workflowdef.SchemaVersionWorkflow:
		return nil, invalid("it is a schema_version %d flow, which no longer runs new tasks: publish a schema_version %d version of it",
			workflowdef.SchemaVersionWorkflow, workflowdef.SchemaVersionChecks)
	case def.SchemaVersion != workflowdef.SchemaVersionChecks:
		return nil, invalid("a task runs schema_version %d flows", workflowdef.SchemaVersionChecks)
	}
	if err := validate(def); err != nil {
		return nil, invalid("%v", err)
	}
	implicitPublish(req, &def)
	implicitFinalize(req, &def)
	f := &flowRun{def: def, tools: map[string]contracts.ToolSpec{}, prompts: map[string]contracts.PinnedPrompt{},
		resume: map[string]contracts.PinnedPrompt{}}
	shas := map[string]string{}
	for _, p := range req.Flow.Prompts {
		if p.ResumeOf != "" {
			f.resume[p.ResumeOf] = p
		} else {
			f.prompts[p.Ref], shas[p.Ref] = p, p.Sha256
		}
	}
	for name, td := range def.Tools {
		argv, err := td.Argv()
		if err != nil {
			return nil, invalid("tool %s: %v", name, err)
		}
		f.tools[name] = contracts.ToolSpec{Command: argv, Evaluator: td.EvaluatorOrDefault(), TimeoutSeconds: td.TimeoutSeconds, Commit: td.Commit}
	}
	for _, s := range slices.Concat(def.Task, def.Final) {
		if _, ok := f.prompts[s.Prompt]; s.Kind == workflowdef.KindAgent && !ok {
			return nil, invalid("step %s: prompt %s is not pinned in the task", s.ID, s.Prompt)
		}
	}
	f.index(shas)
	return f, nil
}

// index derives what the circuit looks up while the task runs: the check
// each step produces, the configuration hash of every check, the correctors
// and the test command. prompts maps "key@version" to the sha256 of the
// pinned prompt.
func (f *flowRun) index(prompts map[string]string) {
	f.checks, f.correctors = map[string]workflowdef.CheckView{}, map[string]bool{}
	for _, c := range f.def.CheckViews() {
		if c.StepID != "" {
			f.checks[c.StepID] = c
		}
	}
	f.hashes = workflowdef.Hashes(f.def, prompts)
	for _, s := range slices.Concat(f.def.Task, f.def.Final) {
		switch {
		case s.OnFail != nil:
			f.correctors[s.OnFail.FeedbackTo] = true
		case s.OnFindings != nil:
			f.correctors[s.OnFindings.FeedbackTo] = true
		}
	}
	for _, s := range f.def.Task {
		if c, ok := f.checks[s.ID]; ok && s.Kind == workflowdef.KindTool && c.Type != workflowdef.CheckReview {
			f.testCommand = f.tools[s.Tool].Command
			break
		}
	}
}

// builtinFlow is the flow of a task created without one, the behaviour of
// the circuit before flows: implement in the session of the unit, run
// TestCommand on the delivery and send its failures back up to
// maxCorrections times, then integrate (or, with a branch per idea, publish
// each unit). A command-only task (no spec) runs TestCommand once. It is an
// internal schema v3 flow, not a published one: TestCommand is its required
// unit check "tests" under the legacy policy; without it the delivery is
// deliberately untested.
func builtinFlow(req contracts.CreateExecutionRequest, maxCorrections int) *flowRun {
	def := workflowdef.Definition{SchemaVersion: workflowdef.SchemaVersionChecks, Policy: workflowdef.PolicyUntested, Checks: map[string]workflowdef.CheckDef{}}
	tests := workflowdef.Step{ID: StepTests, Kind: workflowdef.KindTool, Tool: StepTests, Check: StepTests}
	if len(req.TestCommand) > 0 {
		required := true
		def.Policy = workflowdef.PolicyLegacy
		def.Checks[StepTests] = workflowdef.CheckDef{Type: workflowdef.CheckUnit, Scope: workflowdef.ScopeUnit, Required: &required}
	}
	switch {
	case req.Spec == "":
		def.Task = []workflowdef.Step{tests}
	default:
		def.Task = []workflowdef.Step{{ID: StepImplement, Kind: workflowdef.KindAgent, Session: workflowdef.SessionTask}}
		if len(req.TestCommand) > 0 {
			tests.After = []string{StepImplement}
			tests.OnFail = &workflowdef.OnFail{FeedbackTo: StepImplement, MaxAttempts: maxCorrections}
			def.Task = append(def.Task, tests)
		}
		if req.Integrate {
			def.Final = []workflowdef.Step{{ID: StepIntegrate, Kind: workflowdef.KindIntegrate}}
		}
		implicitPublish(req, &def)
		implicitFinalize(req, &def)
	}
	tool := contracts.ToolSpec{Command: req.TestCommand, Dir: req.TestDir, TimeoutSeconds: req.TimeoutSeconds, Evaluator: req.Evaluator}
	f := &flowRun{def: def, tools: map[string]contracts.ToolSpec{StepTests: tool}}
	f.index(nil)
	if h, ok := f.hashes[StepTests]; ok {
		// The command is not in the definition: it is part of the
		// configuration of the check all the same.
		raw, _ := json.Marshal(tool)
		sum := sha256.Sum256(append([]byte(h), raw...))
		f.hashes[StepTests] = hex.EncodeToString(sum[:])
	}
	return f
}

// feedbackBudget is the default global correction limit of a unit with a
// pinned flow: the sum of the limits of the feedback edges of the stage that
// has most.
func (f *flowRun) feedbackBudget() int {
	most := 0
	for _, steps := range [][]workflowdef.Step{f.def.Task, f.def.Final} {
		sum := 0
		for _, s := range steps {
			sum += maxFeedbacks(s)
		}
		most = max(most, sum)
	}
	return most
}

func maxFeedbacks(s workflowdef.Step) int {
	switch {
	case s.OnFail != nil:
		return s.OnFail.MaxAttempts
	case s.OnFindings != nil:
		return s.OnFindings.MaxAttempts
	}
	return 0
}

func (f *flowRun) step(id string) (workflowdef.Step, bool) {
	s, _, ok := f.def.Step(id)
	return s, ok
}

// progress is the initial view of the flow: every step pending, in the unit
// stage.
func (f *flowRun) progress(ref *contracts.FlowRef) *contracts.ExecutionFlowView {
	v := &contracts.ExecutionFlowView{Stage: string(workflowdef.StageTask), HasTests: f.def.HasTests(), Policy: f.def.PolicyOf()}
	if ref != nil {
		v.FlowID, v.Name, v.Version = ref.FlowID, ref.Name, ref.Version
	}
	for _, stage := range []workflowdef.Stage{workflowdef.StageTask, workflowdef.StageFinal} {
		for _, s := range f.def.StageSteps(stage) {
			v.Steps = append(v.Steps, contracts.FlowStepView{
				ID: s.ID, Stage: string(stage), Kind: string(s.Kind), Status: string(workflowdef.StepPending), MaxFeedbacks: maxFeedbacks(s),
			})
		}
	}
	return v
}

// completeProgress adds to the progress of a restored task, as pending and
// in the order of the flow, the steps the flow has and the progress lacks:
// the publish step added to the tasks with a branch per idea created
// before units were published.
func (f *flowRun) completeProgress(v *contracts.ExecutionFlowView) {
	have := map[string]contracts.FlowStepView{}
	for _, s := range v.Steps {
		have[s.ID] = s
	}
	fresh := f.progress(nil).Steps
	if !slices.ContainsFunc(fresh, func(s contracts.FlowStepView) bool { _, ok := have[s.ID]; return !ok }) {
		return
	}
	steps := make([]contracts.FlowStepView, 0, len(fresh))
	for _, s := range fresh {
		if old, ok := have[s.ID]; ok {
			s = old
		}
		steps = append(steps, s)
		delete(have, s.ID)
	}
	for _, s := range v.Steps {
		if _, left := have[s.ID]; left {
			steps = append(steps, s)
		}
	}
	v.Steps = steps
}

// flowStep is the progress of a step, nil if the flow has no such step.
func (t *execution) flowStep(id string) *contracts.FlowStepView {
	if t.view.Flow == nil {
		return nil
	}
	for i := range t.view.Flow.Steps {
		if t.view.Flow.Steps[i].ID == id {
			return &t.view.Flow.Steps[i]
		}
	}
	return nil
}

func (t *execution) stage() workflowdef.Stage { return workflowdef.Stage(t.view.Flow.Stage) }

// keepSteps copies the state of the unit stage steps (SKIPPED included) into
// the unit being closed: resetStage returns them to pending for the next one.
func (t *execution) keepSteps(u *contracts.ExecutionTaskView) {
	u.Steps = nil
	if t.view.Flow == nil {
		return
	}
	for _, s := range t.view.Flow.Steps {
		if s.Stage == string(workflowdef.StageTask) {
			u.Steps = append(u.Steps, s)
		}
	}
}

// resetStage puts every step of stage back to pending, for a new unit.
func (t *execution) resetStage(stage workflowdef.Stage) {
	if u := t.task(); u != nil && stage == workflowdef.StageTask {
		u.Steps = nil // the unit runs again: the live state is the flow's
	}
	for i := range t.view.Flow.Steps {
		s := &t.view.Flow.Steps[i]
		if s.Stage == string(stage) {
			*s = contracts.FlowStepView{ID: s.ID, Stage: s.Stage, Kind: s.Kind, Status: string(workflowdef.StepPending), MaxFeedbacks: s.MaxFeedbacks}
		}
	}
}

// evalState is the input of workflowdef.Evaluate for the current stage. The
// test facts come from the evidence on the head.
func (t *execution) evalState() workflowdef.State {
	st := workflowdef.State{Steps: map[string]workflowdef.StepState{}, Stage: t.stage(), Risk: t.req.Risk, Complexity: t.complexity(), UnitRisk: t.currentSafety().Risk}
	for _, s := range t.view.Flow.Steps {
		if s.Stage == string(st.Stage) {
			st.Steps[s.ID] = workflowdef.StepState{Status: workflowdef.StepStatus(s.Status), Attempts: s.Runs}
		}
	}
	st.ChangedFiles = t.changedFiles()
	green, failed := workflowdef.TestFacts(t.requirements(), t.view.Checks, t.taskKey(), t.head(), t.flow.hashes)
	st.Facts = map[workflowdef.Predicate]bool{workflowdef.PredRequiredTestsGreen: green, workflowdef.PredRequiredTestsFailed: failed}
	return st
}

// changedFiles are the files_changed of the handoff of the current unit, or
// of every unit in the final stage; nil when no handoff lists them.
func (t *execution) changedFiles() []string {
	tasks := t.view.Tasks
	if u := t.task(); u != nil {
		tasks = []contracts.ExecutionTaskView{*u}
	}
	handoffs := make([]json.RawMessage, 0, len(tasks)+1)
	for _, u := range tasks {
		handoffs = append(handoffs, u.Handoff)
	}
	if len(t.view.Tasks) == 0 {
		handoffs = append(handoffs, t.view.LastHandoff)
	}
	var files []string
	known := false
	for _, h := range handoffs {
		var doc struct {
			FilesChanged *[]string `json:"files_changed"`
		}
		if json.Unmarshal(h, &doc) != nil || doc.FilesChanged == nil {
			continue
		}
		known = true
		for _, f := range *doc.FilesChanged {
			if !slices.Contains(files, f) {
				files = append(files, f)
			}
		}
	}
	if !known {
		return nil
	}
	if files == nil {
		files = []string{}
	}
	return files
}

// sessionFor is the session an agent step runs in: the one of the unit, or
// its own (new for each unit, and always in the final stage).
func (t *execution) sessionFor(step workflowdef.Step) string {
	if !t.sharesTaskSession(step) {
		return t.flowStep(step.ID).SessionID
	}
	if u := t.task(); u != nil {
		return u.SessionID
	}
	return t.view.SessionID
}

// sharesTaskSession reports whether an agent step runs in the session of
// the unit (or of the task, without units).
func (t *execution) sharesTaskSession(step workflowdef.Step) bool {
	return t.stage() == workflowdef.StageTask && step.SessionOrDefault() == workflowdef.SessionTask
}

// taskIndexFor is the unit whose model and selection govern an agent step:
// the current one; for a unit step run again on an integration candidate (no
// current unit), the last one. ok is false for steps of no unit.
func (t *execution) taskIndexFor(step workflowdef.Step) (int, bool) {
	if t.task() != nil {
		return t.view.CurrentTask, true
	}
	if _, stage, _ := t.flow.def.Step(step.ID); stage != workflowdef.StageTask || len(t.view.Tasks) == 0 {
		return 0, false
	}
	return len(t.view.Tasks) - 1, true
}

// modelFor resolves the model of an agent step for the current unit. A unit
// step run again on an integration candidate runs as in the last unit.
func (t *execution) modelFor(step workflowdef.Step) string {
	i, ok := t.taskIndexFor(step)
	if !ok {
		return step.ModelFor(t.req.Model, "")
	}
	m, _ := t.taskChoice(i)
	if m == "" {
		m = t.req.Model
	}
	return step.ModelFor(m, t.req.Tasks[i].Complexity)
}

// advance offers the next step of the flow, skipping the ones whose
// condition is false, and moves on to the next unit, the final stage and the
// final status when a stage is complete and its evidence current. Steps run
// one at a time, in declaration order: they share the worktree of the task.
func (c *Circuit) advance(ctx context.Context, t *execution) error {
	for guard := 0; guard < 1000; guard++ {
		stage := t.stage()
		t.seed(c.clock())
		ev := workflowdef.Evaluate(t.flow.def, t.evalState())
		for _, id := range ev.Satisfied {
			t.flowStep(id).Status = string(workflowdef.StepSkipped)
		}
		for _, s := range t.flow.def.StageSteps(stage) {
			if why, ok := ev.Blocked[s.ID]; ok {
				t.blockStep(s, why)
				return nil
			}
		}
		if len(ev.Ready) > 0 {
			step, _ := t.flow.step(ev.Ready[0])
			started, err := c.start(ctx, t, step)
			if err != nil || started {
				return err
			}
			continue
		}
		var waiting []workflowdef.Step
		for _, s := range t.flow.def.StageSteps(stage) {
			switch workflowdef.StepStatus(t.flowStep(s.ID).Status) {
			case workflowdef.StepRunning:
				return nil
			case workflowdef.StepDone, workflowdef.StepSkipped:
			case workflowdef.StepFailed:
				if !s.Optional {
					waiting = append(waiting, s)
				}
			default:
				waiting = append(waiting, s)
			}
		}
		if len(waiting) > 0 {
			// Nothing can run: the steps left wait on a condition the
			// circuit cannot evaluate. Optional ones do not hold back the
			// flow.
			if !slices.ContainsFunc(waiting, func(s workflowdef.Step) bool { return !s.Optional }) {
				for _, s := range waiting {
					t.flowStep(s.ID).Status = string(workflowdef.StepSkipped)
				}
				continue
			}
			s := waiting[0]
			t.view.Status = contracts.ExecutionBlockedError
			t.view.BlockedReason = taskPrefix(t) + fmt.Sprintf("step %s cannot run: its condition %q cannot be evaluated", s.ID, s.When)
			t.failTask()
			return nil
		}
		// Every step is resolved: the stage only closes with current
		// evidence of every check it requires on the head (an idea finalized
		// was settled by the checks its gate demands).
		if !t.finalized() && t.blockOnPending() {
			return nil
		}
		if stage == workflowdef.StageTask {
			t.taskDone()
			continue
		}
		t.view.Status = finalStatus(t)
		return nil
	}
	return fmt.Errorf("circuit: task %s: the flow does not settle", t.view.ID)
}

// taskDone ends the current unit and starts the next one from its commit,
// or enters the final stage after the last one (a task without units runs
// the unit stage once). With a branch per idea the next unit, and the final
// stage, go on from the published tip of the idea instead, where the unit
// was just published: its own commits are private to its branch.
func (t *execution) taskDone() {
	u := t.task()
	if u != nil {
		u.Status = contracts.TaskDone
		t.keepSteps(u)
		base := u.Commit
		if tip := t.storyTip(); t.storyBranches() && tip != "" {
			base = tip
			t.view.LastCommit = tip
		}
		if p := t.parentOf(u); p != nil && p.Status == contracts.ParentTaskOpen && p.Tip != "" {
			// The next Subtask goes on from the tip of the branch of the Task.
			base = p.Tip
			t.view.LastCommit = p.Tip
		}
		if t.view.CurrentTask+1 < len(t.view.Tasks) {
			t.view.Round = 0
			t.view.CurrentTask++
			next := t.task()
			next.BaseCommit, next.SessionID = base, newUUID()
			t.view.SessionID = next.SessionID
			t.resetStage(workflowdef.StageTask)
			return
		}
	}
	t.enterFinal()
}

// start runs a ready step. It reports false for a step that resolved at
// once (an integrate step in a task without a repository to integrate), and
// true when it runs or the task stopped on it.
func (c *Circuit) start(ctx context.Context, t *execution, step workflowdef.Step) (bool, error) {
	st := t.flowStep(step.ID)
	if step.Kind != workflowdef.KindPublishTask {
		// The first step of a Subtask waits for the branch of its Task.
		if created, err := c.startParentBranch(ctx, t, step); created || err != nil {
			return true, err
		}
	}
	setTask := func(status string) {
		if u := t.task(); u != nil {
			u.Status = status
		}
	}
	switch step.Kind {
	case workflowdef.KindAgent:
		st.Status, st.Runs = string(workflowdef.StepRunning), st.Runs+1
		if !t.sharesTaskSession(step) {
			st.SessionID = newUUID()
		}
		t.view.Status = contracts.ExecutionImplementing
		setTask(contracts.TaskImplementing)
		return true, c.enqueueAgent(ctx, t, step, nil)
	case workflowdef.KindTool:
		st.Status, st.Runs = string(workflowdef.StepRunning), st.Runs+1
		t.view.Status = contracts.ExecutionTesting
		setTask(contracts.TaskTesting)
		return true, c.enqueueTool(ctx, t, step, attempt{})
	case workflowdef.KindIntegrate:
		if !t.req.Integrate || t.req.Spec == "" {
			st.Status = string(workflowdef.StepSkipped)
			return false, nil
		}
		if t.view.IntegrationState == nil && t.blockOnPending() {
			// Nothing is integrated without current evidence of every
			// check the final stage requires. A step run again after a
			// pause goes on with the integration it started.
			return true, nil
		}
		st.Status, st.Runs = string(workflowdef.StepRunning), st.Runs+1
		t.view.Status = contracts.ExecutionIntegrating
		return true, c.startIntegration(ctx, t, step)
	case workflowdef.KindPublishTask:
		if !t.storyBranches() || t.task() == nil {
			// Without a branch of its own there is nothing to publish.
			st.Status = string(workflowdef.StepSkipped)
			return false, nil
		}
		if t.publication() == nil && t.blockOnPending() {
			// Nothing is published without current evidence of every
			// check the unit requires. A step run again after a pause
			// goes on with the publication it started.
			return true, nil
		}
		st.Status, st.Runs = string(workflowdef.StepRunning), st.Runs+1
		return true, c.startPublication(ctx, t, step)
	case workflowdef.KindFinalizeStory:
		if !t.storyBranches() {
			// Without a branch for the idea there is nothing to finalize.
			st.Status = string(workflowdef.StepSkipped)
			return false, nil
		}
		st.Status, st.Runs = string(workflowdef.StepRunning), st.Runs+1
		return true, c.startFinalization(ctx, t, step)
	case workflowdef.KindHuman:
		st.Status, st.Runs = string(workflowdef.StepRunning), st.Runs+1
		t.pause(contracts.ExecutionPause{Reason: contracts.PauseGate, StepID: step.ID, Message: fmt.Sprintf("step %s waits for a person", step.ID)})
		return true, nil
	}
	return false, fmt.Errorf("circuit: step %s has unknown kind %q", step.ID, step.Kind)
}

// agentDone applies the delivery ex of an agent step. A review is recorded
// as the evidence of its check on the commit it reviewed, before a commit of
// the reviewer moves the code; a step whose result is rejected does not
// advance.
func (c *Circuit) agentDone(ctx context.Context, t *execution, step workflowdef.Step, ex *attempt, runnerID string, out contracts.AgentOutput) error {
	if err := c.storyBranchCreated(ctx, t, out.StoryBranch); err != nil {
		return err
	}
	if err := c.taskBranchCreated(ctx, t, out.TaskBranch); err != nil {
		return err
	}
	st := t.flowStep(step.ID)
	t.view.OwnerRunner = runnerID
	if out.SessionID != "" {
		if t.sharesTaskSession(step) {
			t.view.SessionID = out.SessionID
		} else {
			st.SessionID = out.SessionID
		}
	}
	u := t.task()
	if u != nil && t.sharesTaskSession(step) {
		u.SessionID = t.view.SessionID
	}
	if out.Outcome == contracts.OutcomeNeedsHuman {
		// The session waits for the person; the step stays running.
		if u != nil && u.BaseCommit == "" {
			u.BaseCommit = out.TaskBase
		}
		t.askHuman(step, out)
		return nil
	}
	reviewer := step.Output == workflowdef.OutputFindings
	var blocking []contracts.Finding
	if reviewer {
		severities := workflowdef.DefaultFindingSeverities
		if step.OnFindings != nil {
			severities = step.OnFindings.SeveritiesOrDefault()
		}
		blocking = blockingFindings(out.Findings, severities)
	}
	check, producer := t.flow.checks[step.ID]
	if producer {
		if accepted, err := c.recordResult(ctx, t, step, ex, check, len(blocking) == 0, findingsText(blocking), "", ""); !accepted {
			return err
		}
	}
	head := t.head()
	moved := out.Commit != "" && out.Commit != head
	if u != nil && u.BaseCommit == "" && (moved || !reviewer) {
		u.BaseCommit = out.TaskBase
	}
	if !reviewer {
		t.view.LastHandoff = out.Handoff
		if u != nil {
			u.Handoff, u.Commit = out.Handoff, out.Commit
		}
	}
	if moved {
		t.codeChanged(step.ID, head, out.Commit, contracts.ReasonAgentCommit, c.clock())
	}
	outOfPasses := moved && t.countPass(step, head, out.Commit)
	switch {
	case len(blocking) > 0 && step.OnFindings != nil && !outOfPasses:
		text := findingsText(blocking)
		return c.feedback(ctx, t, step, step.OnFindings.FeedbackTo, step.OnFindings.MaxAttempts, feedback{
			testedCommit: t.view.LastCommit,
			diagnostics:  fmt.Sprintf("Findings of the step %s that must be fixed:\n\n%s", step.ID, text),
			findings:     text,
		})
	case len(blocking) > 0 && producer && step.OnFindings == nil:
		// A failed review without feedback: Evaluate decides, a retry or
		// a block.
		st.Status = string(workflowdef.StepFailed)
	default:
		t.stepDone(step)
	}
	if outOfPasses {
		return nil
	}
	return c.advance(ctx, t)
}

// toolDone applies the result ex of a tool step: the evidence of the check
// it produces, if any, and the commit of a tool that modifies the tree. A
// step whose result is rejected does not advance.
func (c *Circuit) toolDone(ctx context.Context, t *execution, step workflowdef.Step, ex *attempt, out contracts.ToolOutput) error {
	if err := c.storyBranchCreated(ctx, t, out.StoryBranch); err != nil {
		return err
	}
	if err := c.taskBranchCreated(ctx, t, out.TaskBranch); err != nil {
		return err
	}
	st := t.flowStep(step.ID)
	head := t.head()
	passed := out.Outcome == contracts.OutcomeTestsPassed
	if check, ok := t.flow.checks[step.ID]; ok {
		diag := ""
		if !passed {
			diag = diagnostics(&out)
		}
		if accepted, err := c.recordResult(ctx, t, step, ex, check, passed, diag, out.TargetCommit, out.TargetTree); !accepted {
			return err
		}
	} else if t.req.Spec != "" && out.TargetCommit != head {
		return c.reject(ctx, t, step, ex, out.TargetCommit)
	}
	if out.TreeChanged {
		t.treeAltered(step.ID, c.clock())
	}
	// A tool that modifies the tree (formatter, autofix) committed.
	moved := out.Commit != "" && out.Commit != out.TargetCommit
	if moved {
		t.codeChanged(step.ID, head, out.Commit, contracts.ReasonToolCommit, c.clock())
	}
	if passed {
		t.stepDone(step)
	} else {
		st.Status = string(workflowdef.StepFailed)
	}
	if moved && t.countPass(step, head, out.Commit) {
		return nil
	}
	switch out.Outcome {
	case contracts.OutcomeTestsPassed:
		return c.advance(ctx, t)
	case contracts.OutcomeTestsFailed:
		if step.OnFail != nil {
			return c.feedback(ctx, t, step, step.OnFail.FeedbackTo, step.OnFail.MaxAttempts, feedback{testedCommit: t.view.LastCommit, diagnostics: diagnostics(&out)})
		}
		// Evaluate decides: a retry, an optional step that does not hold
		// the flow back, or a block.
		return c.advance(ctx, t)
	default:
		if step.Optional {
			return c.advance(ctx, t)
		}
		t.view.Status = contracts.ExecutionBlockedError
		t.view.BlockedReason = taskPrefix(t) + "tool execution error: " + out.Classification
		t.failTask()
		return nil
	}
}

// feedback resumes the session of the agent step to with the failure or
// findings of from, within the limit of the edge and the global limit of
// the unit. The steps after to run again on the corrected commit. Out of
// corrections, the task waits for a person with the correction it did not
// send.
func (c *Circuit) feedback(ctx context.Context, t *execution, from workflowdef.Step, to string, limit int, fb feedback) error {
	st := t.flowStep(from.ID)
	st.Status = string(workflowdef.StepFailed)
	if st.Feedbacks >= limit || t.stageFeedbacks() >= t.view.MaxCorrections {
		t.pause(contracts.ExecutionPause{
			Reason: contracts.PauseLimit, StepID: from.ID,
			Message:    fmt.Sprintf("%s still failing after %d corrections; human intervention required", from.ID, t.view.Round),
			FeedbackTo: to, TestedCommit: fb.testedCommit, Diagnostics: fb.diagnostics, Findings: fb.findings,
		})
		return nil
	}
	return c.sendFeedback(ctx, t, from, to, limit, fb)
}

// sendFeedback resumes the session of to with fb, without checking limits.
func (c *Circuit) sendFeedback(ctx context.Context, t *execution, from workflowdef.Step, to string, limit int, fb feedback) error {
	st := t.flowStep(from.ID)
	target, ok := t.flow.step(to)
	if !ok || target.Kind != workflowdef.KindAgent {
		return fmt.Errorf("circuit: step %s feeds back to %q, which is not an agent", from.ID, to)
	}
	st.Feedbacks++
	t.view.Round++
	st.Status = string(workflowdef.StepPending) // it runs again after the correction
	for _, id := range t.dependents(to) {
		s := t.flowStep(id)
		s.Status = string(workflowdef.StepPending)
	}
	ts := t.flowStep(to)
	ts.Status, ts.Runs = string(workflowdef.StepRunning), ts.Runs+1
	t.view.Status = contracts.ExecutionCorrecting
	if u := t.task(); u != nil {
		u.Round, u.Status = t.view.Round, contracts.TaskCorrecting
	}
	fb.from, fb.max = from.ID, limit
	return c.enqueueAgent(ctx, t, target, &fb)
}

// stageFeedbacks counts the corrections sent in the current unit (or in the
// final stage), against the global limit of the task.
func (t *execution) stageFeedbacks() int {
	n := 0
	for _, s := range t.view.Flow.Steps {
		if s.Stage == t.view.Flow.Stage {
			n += s.Feedbacks
		}
	}
	return n
}

// dependents lists the steps of the current stage that run after id,
// directly or not.
func (t *execution) dependents(id string) []string {
	steps := t.flow.def.StageSteps(t.stage())
	after := map[string]bool{id: true}
	var out []string
	for changed := true; changed; {
		changed = false
		for _, s := range steps {
			if after[s.ID] {
				continue
			}
			if slices.ContainsFunc(s.After, func(d string) bool { return after[d] }) {
				after[s.ID] = true
				out = append(out, s.ID)
				changed = true
			}
		}
	}
	return out
}

// blockStep pauses the task on a failed step that cannot run again, until a
// person retries or stops it. A command-only task just fails.
func (t *execution) blockStep(step workflowdef.Step, why workflowdef.BlockReason) {
	if t.req.Spec == "" {
		t.view.Status = ExecutionTestsFailed
		return
	}
	msg := fmt.Sprintf("%s failed and has no feedback nor retries; human intervention required", step.ID)
	if why == workflowdef.BlockAttemptLimit {
		msg = fmt.Sprintf("%s failed after %d attempts; human intervention required", step.ID, t.flowStep(step.ID).Runs)
	}
	t.pause(contracts.ExecutionPause{Reason: contracts.PauseLimit, StepID: step.ID, Message: msg})
}

func blockingFindings(findings []contracts.Finding, severities []string) []contracts.Finding {
	var out []contracts.Finding
	for _, f := range findings {
		if slices.Contains(severities, strings.ToLower(strings.TrimSpace(f.Severity))) {
			out = append(out, f)
		}
	}
	return out
}

func findingsText(findings []contracts.Finding) string {
	var b strings.Builder
	for _, f := range findings {
		fmt.Fprintf(&b, "- [%s] %s", f.Severity, f.Title)
		if f.File != "" {
			fmt.Fprintf(&b, " (%s)", f.File)
		}
		b.WriteString("\n")
		if d := strings.TrimSpace(f.Detail); d != "" {
			b.WriteString("  " + strings.ReplaceAll(d, "\n", "\n  ") + "\n")
		}
	}
	return b.String()
}

// legacyProgress rebuilds the progress of a task persisted before flows:
// the step of its latest execution is the running one ("fix" was the
// correction of implement), the steps declared before it are done.
// legacyFixStep was the correction of implement before workflows.
const legacyFixStep = "fix"

func (f *flowRun) legacyProgress(t *execution) *contracts.ExecutionFlowView {
	v := f.progress(nil)
	if len(t.attempts) == 0 {
		return v
	}
	last := t.attempts[len(t.attempts)-1]
	id := last.stepID
	if id == legacyFixStep {
		id = StepImplement
	}
	if id == StepIntegrate {
		v.Stage = string(workflowdef.StageFinal)
	}
	for i := range v.Steps {
		s := &v.Steps[i]
		if s.Stage != v.Stage {
			if s.Stage == string(workflowdef.StageTask) {
				s.Status = string(workflowdef.StepDone)
			}
			continue
		}
		if s.ID == id {
			s.Status = string(workflowdef.StepRunning)
			if last.endedAt != nil {
				s.Status = string(workflowdef.StepDone)
			}
			break
		}
		s.Status = string(workflowdef.StepDone)
	}
	for i := range v.Steps {
		if s := &v.Steps[i]; s.ID == StepTests {
			s.Feedbacks = t.view.Round
		}
	}
	return v
}

// storyBranchCreated applies the report of the branch of the idea the runner
// created for the task: the task goes on with the effective name, which the
// server records with the commit the branch started from. It does nothing
// once the branch is recorded or for a task of another lifecycle.
func (c *Circuit) storyBranchCreated(ctx context.Context, t *execution, created *contracts.StoryBranchCreated) error {
	if created == nil || t.view.Lifecycle != contracts.LifecycleStoryBranchV1 || t.view.StoryBaseSHA != "" {
		return nil
	}
	if created.Name == "" || created.BaseSHA == "" {
		return fmt.Errorf("the runner reported an idea branch without name or base commit")
	}
	if c.storyBranch != nil {
		if err := c.storyBranch(ctx, t.view.StoryBranchID, *created); err != nil {
			return fmt.Errorf("record the idea branch %s: %w", created.Name, err)
		}
	}
	t.view.Branch, t.view.StoryBaseSHA, t.view.StoryTipSHA = created.Name, created.BaseSHA, created.BaseSHA
	return nil
}

// taskBranchCreated applies the report of the branch of the current unit the
// runner created: the server records it and the unit goes on on it. It does
// nothing once the branch is recorded or for a task of another lifecycle; a
// unit reported on another branch than the one it works on is an error.
func (c *Circuit) taskBranchCreated(ctx context.Context, t *execution, created *contracts.TaskBranchCreated) error {
	u := t.pubTask()
	if created == nil || !t.storyBranches() || u == nil || u.TaskBranch == created.Name {
		return nil
	}
	switch {
	case u.TaskBranch != "":
		return fmt.Errorf("the runner reported the branch %s for unit %s, which works on %s", created.Name, u.ID, u.TaskBranch)
	case created.Name == "" || created.BaseSHA == "":
		return fmt.Errorf("the runner reported a unit branch without name or base commit")
	}
	if c.taskBranch != nil {
		created := *created
		created.ParentTaskID = u.ParentTaskID
		if err := c.taskBranch(ctx, t.view.StoryBranchID, t.view.ID, u.ID, created); err != nil {
			return fmt.Errorf("record the branch %s of unit %s: %w", created.Name, u.ID, err)
		}
	}
	u.TaskBranch = created.Name
	return nil
}

// storyBranches reports whether the task runs with a branch per idea and per
// unit (contracts.LifecycleStoryBranchV1).
func (t *execution) storyBranches() bool {
	return t.view.Lifecycle == contracts.LifecycleStoryBranchV1
}

// storyTip is the published tip of the branch of the idea, "" until the
// runner has created it. A task recorded before the tip was kept apart
// starts from the base.
func (t *execution) storyTip() string {
	if t.view.StoryTipSHA != "" {
		return t.view.StoryTipSHA
	}
	return t.view.StoryBaseSHA
}
