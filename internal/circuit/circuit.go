// Package circuit orchestrates a development task in memory by interpreting
// the flow pinned in the task: for each unit of development the steps of the
// "unit" stage (agents, tools), feeding failures and findings back to the
// same agent session a bounded number of times, then the "final" stage once
// (integration and the like). It decides transitions deterministically; it
// never runs agents or tools.
package circuit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"dor/internal/gitname"
	"dor/internal/work"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

var (
	ErrNotFound = errors.New("circuit: task not found")
	ErrInvalid  = errors.New("circuit: invalid task")
)

// Step ids of the built-in flow, run by a task created without a flow.
const (
	StepImplement = "implement"
	StepTests     = "tests"
	// StepIntegrate brings the final commit into the base branch of the
	// runner repository before the task ends (CreateExecutionRequest.Integrate).
	StepIntegrate = "integrate"

	// ExecutionTestsFailed ends a command-only task whose command failed.
	ExecutionTestsFailed = "TESTS_FAILED"

	defaultMaxCorrections = 3
	defaultAgentType      = "implementer"
	itemMaxAttempts       = 2
)

var (
	toolSchema      = work.Schema{Required: []string{"outcome", "target_commit"}, Properties: map[string]string{"outcome": "string", "target_commit": "string", "exit_code": "integer"}}
	agentSchema     = work.Schema{Required: []string{"outcome", "commit", "session_id", "handoff"}, Properties: map[string]string{"outcome": "string", "commit": "string", "session_id": "string", "handoff": "object"}}
	integrateSchema = work.Schema{Required: []string{"outcome", "mode", "branch", "commit"}, Properties: map[string]string{"outcome": "string", "mode": "string", "branch": "string", "commit": "string", "commits": "integer",
		"candidate": "string", "base_tip": "string", "patch_id": "string", "commit_patch_id": "string", "moved": "boolean"}}
)

type attempt struct {
	itemID       string
	stepID       string
	task         string // id of the unit of development, if any
	kind         string
	round        int
	targetCommit string
	feedbackFrom string
	promptRef    string
	promptSha256 string
	// checkAttempt numbers the run of the check the step produces, if any:
	// only the result of the latest run becomes its evidence, in scope (that
	// of the check, or the integration scope on a candidate).
	checkAttempt int
	scope        string
	// gate is the gate whose candidate a check execution runs on in a worktree
	// apart, when it is not the one of the scope (finalize_idea, integration).
	gate string
	// operation is the integration operation of the idea an execution
	// belongs to (its preparation, or a check of its gate).
	operation string
	// phase is the phase of an integrate execution; empty for the one-shot
	// integration queued before checked integration.
	phase     string
	output    json.RawMessage
	outcome   string
	errorKind string
	message   string
	createdAt time.Time
	endedAt   *time.Time
}

type execution struct {
	view     contracts.ExecutionView
	req      contracts.CreateExecutionRequest
	attempts []*attempt
	// flow is derived from req; its progress lives in view.Flow. nil only
	// for a restored task whose flow cannot be rebuilt.
	flow *flowRun
	// budgetSaved counts the budget events of the view the store has.
	budgetSaved int
}

// Circuit holds tasks in memory. Each transition happens under one mutex,
// together with the work item it enqueues.
type Circuit struct {
	mu         sync.Mutex
	queue      *work.Queue
	clock      func() time.Time
	executions map[string]*execution
	order      []string
	byItem     map[string]string // work item id -> task id
	store      Store             // nil: tasks are kept in memory only
	// branchTaken reports branch names held outside the tasks (the branches
	// of the ideas). It is called under mu, so it must not block.
	branchTaken func(name string) bool
	// storyBranch records the branch of an idea the runner created for a task.
	// It is called under mu.
	storyBranch func(ctx context.Context, storyBranchID string, created contracts.StoryBranchCreated) error
	// taskBranch records the branch of a unit the runner created for a task.
	// It is called under mu.
	taskBranch func(ctx context.Context, storyBranchID, executionID, taskID string, created contracts.TaskBranchCreated) error
	// publications serializes and records the publications of units (nil:
	// they are only kept in the task).
	publications Publications
	// integrations records the integration operations of ideas (nil: they
	// are only kept in the task).
	integrations Integrations
	// resolver is the conflict resolver of the tasks created without one.
	resolver *contracts.AgentRole
	// reporter is the Task reporter of the executions created without one.
	reporter *contracts.AgentRole
}

func New(queue *work.Queue, clock func() time.Time) *Circuit {
	return &Circuit{queue: queue, clock: clock, executions: map[string]*execution{}, byItem: map[string]string{}}
}

// Create validates the request, pins its flow and enqueues the first step.
func (c *Circuit) Create(ctx context.Context, req contracts.CreateExecutionRequest) (contracts.ExecutionView, error) {
	if req.Spec == "" && req.Flow != nil {
		return contracts.ExecutionView{}, fmt.Errorf("%w: a flow requires a spec", ErrInvalid)
	}
	if req.Spec == "" && len(req.TestCommand) == 0 {
		return contracts.ExecutionView{}, fmt.Errorf("%w: test_command is required without a spec", ErrInvalid)
	}
	if req.Spec == "" && len(req.Tasks) > 0 {
		return contracts.ExecutionView{}, fmt.Errorf("%w: units require a spec", ErrInvalid)
	}
	if req.Evaluator == "" {
		req.Evaluator = contracts.EvaluatorExitCode
	}
	if req.Evaluator != contracts.EvaluatorExitCode && req.Evaluator != contracts.EvaluatorGoTestJSON {
		return contracts.ExecutionView{}, fmt.Errorf("%w: unknown evaluator %q", ErrInvalid, req.Evaluator)
	}
	if req.Risk != "" && !slices.Contains(workflowdef.RiskLevels, req.Risk) {
		return contracts.ExecutionView{}, fmt.Errorf("%w: unknown risk %q (want one of %v)", ErrInvalid, req.Risk, workflowdef.RiskLevels)
	}
	if req.BaseRef == "" {
		req.BaseRef = "HEAD"
	}
	if req.AgentType == "" {
		req.AgentType = defaultAgentType
	}
	if req.Branch != "" && !gitname.Valid(req.Branch) {
		return contracts.ExecutionView{}, fmt.Errorf("%w: invalid branch name %q", ErrInvalid, req.Branch)
	}
	lifecycle := contracts.EffectiveLifecycle(req.Lifecycle)
	if err := validateLifecycle(req, lifecycle); err != nil {
		return contracts.ExecutionView{}, err
	}
	maxCorrections := defaultMaxCorrections
	if req.MaxCorrections != nil {
		if *req.MaxCorrections < 0 {
			return contracts.ExecutionView{}, fmt.Errorf("%w: max_corrections must be >= 0", ErrInvalid)
		}
		maxCorrections = *req.MaxCorrections
	}
	flow, err := newFlowRun(req, maxCorrections, false)
	if err != nil {
		return contracts.ExecutionView{}, err
	}
	if req.Flow != nil && req.MaxCorrections == nil {
		// A pinned flow sets its own limits; the global one per unit is
		// their sum, so it only matters when the request lowers it.
		maxCorrections = flow.feedbackBudget()
	}
	if req.Tasks, err = pinSelections(req.Tasks, flow.def); err != nil {
		return contracts.ExecutionView{}, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock()
	id := "T-" + randomHex(4)
	branch := gitname.Prefix + id
	if req.Branch != "" {
		branch = c.uniqueBranchLocked(req.Branch)
	}
	t := &execution{req: req, flow: flow, view: contracts.ExecutionView{
		InheritedContext: req.InheritedContext,
		ID:               id,
		StoryID:          req.StoryID,
		Model:            req.Model,
		RepoPath:         req.RepoPath,
		RepoURL:          req.RepoURL,
		Branch:           branch,
		BaseRef:          req.BaseRef,
		MaxCorrections:   maxCorrections,
		Tasks:            taskViews(req.Tasks),
		Flow:             flow.progress(req.Flow),
		Risk:             req.Risk,
		ChecksVersion:    contracts.ChecksVersion,
		Lifecycle:        lifecycle,
		StoryBranchID:    req.StoryBranchID,
		Policy:           flow.def.PolicyOf(),
		CreatedAt:        now,
		UpdatedAt:        now,
	}}
	t.view.Events = append(t.view.Events, unmetSafeguards(req.Tasks, flow.def, now)...)
	if req.UrgentSkipPublishChecks {
		t.view.UrgentSkipPublishChecks, t.view.UrgentSkipBy, t.view.UrgentSkipAt = true, req.UrgentSkipBy, &now
	}
	if req.Spec != "" {
		t.view.SessionID = newUUID()
		if u := t.task(); u != nil {
			u.SessionID = t.view.SessionID
		}
	}
	if err := c.advance(ctx, t); err != nil {
		return contracts.ExecutionView{}, err
	}
	if err := c.save(ctx, t); err != nil {
		return contracts.ExecutionView{}, err
	}
	c.executions[id] = t
	c.order = append(c.order, id)
	return c.viewLocked(ctx, t), nil
}

// Get returns the task with every execution.
func (c *Circuit) Get(ctx context.Context, id string) (contracts.ExecutionView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.executions[id]
	if !ok {
		return contracts.ExecutionView{}, ErrNotFound
	}
	return c.viewLocked(ctx, t), nil
}

// WaitingHuman reports whether a task waits for a person. It reads the status
// only: it builds no view, so it is cheap to ask for many tasks.
func (c *Circuit) WaitingHuman(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.executions[id]
	return ok && t.view.Status == contracts.ExecutionWaitingHuman
}

// PinnedFlow returns the flow pinned in the task (its definition and
// prompts), nil when the task runs the built-in flow.
func (c *Circuit) PinnedFlow(id string) (*contracts.FlowRef, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.executions[id]
	if !ok {
		return nil, ErrNotFound
	}
	if t.req.Flow == nil {
		return nil, nil
	}
	f := *t.req.Flow
	return &f, nil
}

// List returns every task, oldest first.
func (c *Circuit) List(ctx context.Context) []contracts.ExecutionView {
	c.mu.Lock()
	defer c.mu.Unlock()
	views := make([]contracts.ExecutionView, 0, len(c.order))
	for _, id := range c.order {
		views = append(views, c.viewLocked(ctx, c.executions[id]))
	}
	return views
}

// ResultAccepted applies the transition for a newly stored result. It must
// not be called for replayed results.
func (c *Circuit) ResultAccepted(ctx context.Context, workItemID string, output json.RawMessage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.resultAccepted(ctx, workItemID, output)
	if t, _ := c.lookup(workItemID); t != nil {
		if serr := c.save(ctx, t); err == nil {
			err = serr
		}
	}
	return err
}

func (c *Circuit) resultAccepted(ctx context.Context, workItemID string, output json.RawMessage) error {
	t, ex := c.lookup(workItemID)
	if t == nil {
		return nil // not a task item
	}
	item, err := c.queue.Get(ctx, workItemID)
	if err != nil {
		return err
	}
	now := c.clock()
	ex.output = output
	ex.endedAt = &now
	t.view.UpdatedAt = now
	if t.flow == nil || t.view.Flow == nil {
		ex.message = "the flow of the task is not available: result recorded, no transition"
		return nil
	}
	if ex.kind == contracts.KindTaskReport {
		var out contracts.TaskReportOutput
		if err := json.Unmarshal(output, &out); err != nil {
			c.reportFailed(t, ex, "invalid_output", err.Error())
			return nil
		}
		c.reportDone(t, ex, out)
		return nil
	}
	if ex.phase == phaseSyncTarget {
		return c.syncResult(ctx, t, ex, output)
	}
	if ex.operation != "" {
		return c.integrationResult(ctx, t, ex, output)
	}
	stepID := ex.stepID
	if stepID == legacyFixStep {
		stepID = StepImplement
	}
	step, ok := t.flow.step(stepID)
	if !ok {
		ex.message = fmt.Sprintf("step %q is not in the flow of the task", ex.stepID)
		return nil
	}
	if ex.scope == workflowdef.ScopeIntegration {
		return c.candidateChecked(ctx, t, step, ex, output)
	}
	if ex.scope == workflowdef.ScopePublish {
		return c.publishChecked(ctx, t, step, ex, output)
	}
	if ex.gate == workflowdef.GateFinalizeStory {
		return c.finalizeChecked(ctx, t, step, ex, output)
	}

	switch ex.kind {
	case "agent":
		var out contracts.AgentOutput
		if err := json.Unmarshal(output, &out); err != nil {
			return err
		}
		ex.outcome = out.Outcome
		t.budgetSpent(step, ex, now)
		return c.agentDone(ctx, t, step, ex, item.RunnerID, out)

	case "tool":
		var out contracts.ToolOutput
		if err := json.Unmarshal(output, &out); err != nil {
			return err
		}
		ex.outcome = out.Outcome
		return c.toolDone(ctx, t, step, ex, out)

	case contracts.KindIntegrate:
		var out contracts.IntegrateOutput
		if err := json.Unmarshal(output, &out); err != nil {
			return err
		}
		ex.outcome = out.Outcome
		return c.integrateDone(ctx, t, step, ex, out)

	case contracts.KindPublishTask:
		var out contracts.PublishTaskOutput
		if err := json.Unmarshal(output, &out); err != nil {
			return err
		}
		ex.outcome = out.Outcome
		return c.publishDone(ctx, t, step, ex, out)

	case contracts.KindMergeTask:
		var out contracts.MergeTaskOutput
		if err := json.Unmarshal(output, &out); err != nil {
			return err
		}
		ex.outcome = out.Outcome
		return c.mergeDone(ctx, t, step, ex, out)

	case contracts.KindCreateTaskBranch:
		var out contracts.CreateTaskBranchOutput
		if err := json.Unmarshal(output, &out); err != nil {
			return err
		}
		ex.outcome = out.Outcome
		return c.parentBranchDone(ctx, t, step, ex, item.RunnerID, out)
	}
	return nil
}

// FailureRecorded updates the task after the queue recorded a typed failure.
func (c *Circuit) FailureRecorded(ctx context.Context, sub work.FailureSubmission, message string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.failureRecorded(ctx, sub, message)
	if t, _ := c.lookup(sub.WorkItemID); t != nil {
		if serr := c.save(ctx, t); err == nil {
			err = serr
		}
	}
	return err
}

func (c *Circuit) failureRecorded(ctx context.Context, sub work.FailureSubmission, message string) error {
	t, ex := c.lookup(sub.WorkItemID)
	if t == nil {
		return nil
	}
	item, err := c.queue.Get(ctx, sub.WorkItemID)
	if err != nil {
		return err
	}
	now := c.clock()
	if t.view.OwnerRunner == "" {
		t.view.OwnerRunner = sub.RunnerID
	}
	ex.errorKind = sub.ErrorKind
	ex.message = message
	if len(sub.Metrics) > 0 {
		// The metrics of a failed invocation (contracts.FailureMetrics) are
		// kept as the output of the execution, as those of a delivery are.
		ex.output = sub.Metrics
	}
	t.view.UpdatedAt = now
	if ex.kind == contracts.KindTaskReport {
		// The report does not block anything: a failed one is retried by a person.
		if item.Status == work.ItemFailed {
			ex.endedAt = &now
			c.reportFailed(t, ex, sub.ErrorKind, message)
		}
		return nil
	}
	if ex.phase == phaseSyncTarget {
		// The sync of a correction fails; the task, which ended, is left as it is.
		if item.Status == work.ItemFailed {
			ex.endedAt = &now
			c.syncStopped(ctx, t, ex, contracts.SyncFailed, fmt.Sprintf("%s failed: %s", ex.stepID, sub.ErrorKind), message)
		}
		return nil
	}
	if ex.operation != "" {
		// The integration of the idea fails; the task, which ended, is
		// left as it is.
		if item.Status == work.ItemFailed {
			ex.endedAt = &now
			c.integrationItemFailed(ctx, t, ex, fmt.Sprintf("%s failed: %s", ex.stepID, sub.ErrorKind), message)
		}
		return nil
	}
	if len(sub.Metrics) > 0 && ex.kind == "agent" && t.flow != nil {
		if step, ok := t.flow.step(ex.stepID); ok {
			t.budgetSpent(step, ex, now)
		}
	}
	if item.Status == work.ItemFailed {
		ex.endedAt = &now
		if t.stoppedByBudget(ex, sub.ErrorKind, message, sub.Metrics) {
			// The budget of the unit ran out: the task waits for a
			// person to extend it instead of failing.
			return nil
		}
		t.view.Status = contracts.ExecutionBlockedFailure
		t.view.BlockedReason = fmt.Sprintf("%s failed: %s", ex.stepID, sub.ErrorKind)
		if strings.TrimSpace(message) != "" {
			t.view.BlockedReason += ": " + message
		}
		if st := t.flowStep(t.ownerStep(ex)); st != nil {
			st.Status = string(workflowdef.StepFailed)
		}
		if publishing(ex) {
			// The publication stops; what the runner left is kept.
			c.releaseStoryBranch(ctx, t)
		}
		if ex.task != "" {
			t.view.BlockedReason = taskPrefix(t) + t.view.BlockedReason
			t.failTask()
		}
	}
	return nil
}

func (c *Circuit) lookup(workItemID string) (*execution, *attempt) {
	t, ok := c.executions[c.byItem[workItemID]]
	if !ok {
		return nil, nil
	}
	for _, ex := range t.attempts {
		if ex.itemID == workItemID {
			return t, ex
		}
	}
	return nil, nil
}

// workspace locates the code of the next action of t. With a branch per
// idea, a unit runs on a branch and in a worktree of its own, which start at
// the published tip of the idea.
func (c *Circuit) workspace(t *execution) *contracts.Workspace {
	ws := &contracts.Workspace{RepoPath: t.view.RepoPath, RepoURL: t.view.RepoURL, Branch: t.view.Branch, BaseRef: t.view.BaseRef, ContextRepos: t.req.ContextRepos,
		StoryBranch: t.storyBranches(), StoryBaseSHA: t.view.StoryBaseSHA, StoryExpectedBase: t.req.StoryExpectedBase}
	if u := t.task(); u != nil && t.storyBranches() {
		base := u.BaseCommit
		if base == "" {
			base = t.storyTip()
		}
		ws.Task = &contracts.WorkspaceTask{Index: t.view.CurrentTask + 1, ID: u.ID, Base: base, Branch: u.TaskBranch, Candidate: t.candidate()}
		if p := t.currentParent(); p != nil && p.Branch != "" && ws.Task.Candidate == "" && t.merging() == nil {
			// A Subtask starts at the tip of the branch of its Task.
			ws.Task.Base, ws.Task.ParentBranch = base, p.Branch
		}
	} else if t.storyBranches() && t.stage() == workflowdef.StageFinal {
		ws.Task = t.finalWorkspaceTask()
	}
	return ws
}

// enqueueAgent queues an agent step. With fb it resumes the session of the
// step with the feedback of a failing tool, the findings of an adversary or
// the response of a person.
func (c *Circuit) enqueueAgent(ctx context.Context, t *execution, step workflowdef.Step, fb *feedback) error {
	agentType := step.AgentType
	if agentType == "" {
		agentType = t.req.AgentType
	}
	spec := &contracts.AgentSpec{AgentType: agentType, Model: t.modelFor(step), Spec: t.req.Spec, SessionID: t.sessionFor(step), TestCommand: t.flow.testCommand, Output: step.Output}
	input := t.view.BaseRef
	affinity := ""
	if t.view.LastCommit != "" {
		// Every step after the first delivery runs in the worktree of the
		// owner runner, on top of the latest commit.
		input = t.view.LastCommit
		affinity = t.view.OwnerRunner
	}
	if p := t.currentParent(); p != nil && p.Branch != "" && affinity == "" {
		// The branch of the Task is in the repository of its owner.
		affinity = t.view.OwnerRunner
	}
	if t.holdForBudget(step, fb) {
		return nil
	}
	if u := t.task(); u != nil {
		// Each unit runs with its own model and effort in a session of its
		// own, from the second one on on top of the commit of the previous
		// unit (of the published tip of the idea, with a branch per idea).
		_, spec.Effort = t.taskChoice(t.view.CurrentTask)
		spec.Enforcement = t.taskEnforcement(step, t.view.CurrentTask)
		spec.Task = &contracts.AgentTask{ID: u.ID, Title: u.Title, Index: t.view.CurrentTask + 1, Total: len(t.view.Tasks), Spec: t.req.Tasks[t.view.CurrentTask].Spec}
		spec.TaskBase = u.BaseCommit
		// The agent of a task gets its own .md and the summaries of the
		// work done, not the whole plan: the story is its title and goal.
		spec.Spec = storyOf(t.req)
		spec.PreviousTasks = previousTasks(t, t.view.CurrentTask)
		if fb == nil && t.view.ResetTo != "" {
			// The first agent of a unit replanned after a redesign
			// drops what the worktree holds past the last green commit.
			spec.ResetTo, t.view.ResetTo = t.view.ResetTo, ""
		}
	}
	extra := attempt{}
	if fb != nil {
		spec.Resume = true
		spec.PreviousHandoff = t.view.LastHandoff
		spec.TestedCommit = fb.testedCommit
		spec.Diagnostics = fb.diagnostics
		spec.HumanReply = fb.reply()
		if fb.testedCommit != "" {
			// Empty only for the session of an agent stopped by its
			// budget before anything was committed.
			input = fb.testedCommit
		}
		affinity = t.view.OwnerRunner // the session lives on this runner
		extra.feedbackFrom = fb.from
	}
	t.renderPrompt(step, spec, fb)
	if fb != nil && fb.humanNote != "" {
		note := "\n\n## Instruction from the person on retry\n\n" + fb.humanNote
		if spec.Prompt != "" {
			spec.Prompt += note
		} else {
			// The runner builds the correction prompt from Diagnostics when
			// there is no pinned resume template.
			spec.Diagnostics += note
		}
	}
	spec.Instructions = t.instructions(step, spec, fb)
	extra.promptRef, extra.promptSha256 = spec.PromptRef, spec.PromptSha256
	action := contracts.RunnerAction{Agent: spec}
	return c.enqueue(ctx, t, step.ID, "agent", input, affinity, agentSchema, action, extra)
}

// enqueueTool queues a tool step on the latest delivery (on BaseRef for a
// command-only task), in the worktree of the runner that holds it.
func (c *Circuit) enqueueTool(ctx context.Context, t *execution, step workflowdef.Step, extra attempt) error {
	tool := t.flow.tools[step.Tool]
	tool.Command = slices.Clone(tool.Command)
	commit := ""
	if t.req.Spec != "" {
		commit = t.head()
	}
	tool.TargetCommit = commit
	// What the tool commits is squashed into the commit of the unit, except
	// with a branch per idea, whose units are published as one commit.
	if u := t.task(); u != nil && tool.Commit && !t.storyBranches() {
		tool.TaskBase = u.BaseCommit
	}
	input := commit
	if input == "" {
		input = t.view.BaseRef
	}
	return c.enqueue(ctx, t, step.ID, "tool", input, t.view.OwnerRunner, toolSchema, contracts.RunnerAction{Tool: &tool}, extra)
}

// enqueueIntegrate queues a phase of the checked integration of the
// delivery into the base branch (see startIntegration). The branch and its
// worktree live on the runner that delivered; only a runner that runs the
// phases gets it, so without one the task waits.
func (c *Circuit) enqueueIntegrate(ctx context.Context, t *execution, step workflowdef.Step, spec contracts.IntegrateSpec) error {
	spec.TargetBranch, spec.Tasks = t.view.BaseRef, len(t.view.Tasks)
	return c.enqueue(ctx, t, step.ID, contracts.KindIntegrate, spec.Commit, t.view.OwnerRunner, integrateSchema, contracts.RunnerAction{Integrate: &spec}, attempt{phase: spec.Phase})
}

// finalStatus is TESTS_GREEN for a task whose policy has tests and whose
// evidence is current on its delivery, DELIVERED otherwise: a deliberately
// untested flow, or a legacy one without tests.
func finalStatus(t *execution) string {
	if t.greenCommit() != "" {
		return contracts.ExecutionTestsGreen
	}
	return contracts.ExecutionDelivered
}

func (c *Circuit) enqueue(ctx context.Context, t *execution, step, kind, input, affinity string, schema work.Schema, action contracts.RunnerAction, extra attempt) error {
	capability := ""
	switch {
	case kind == "agent" && affinity == "":
		// The first agent item picks the runner that will own the
		// worktree, where every later unit runs: it must run every model
		// of the task.
		capability = work.Capabilities(implementCapability(t.models()...), t.enforcementCapabilities(step, true))
	case kind == "agent":
		capability = work.Capabilities(implementCapability(action.Agent.Model), t.enforcementCapabilities(step, false))
	case kind == contracts.KindIntegrate:
		capability = work.Capabilities(contracts.CapabilityIntegrate, contracts.CapabilityIntegrateChecked)
	case kind == contracts.KindPublishTask, kind == contracts.KindIntegrationPrepare, kind == contracts.KindIntegrationPublish,
		kind == contracts.KindIntegrationCancel, kind == contracts.KindSyncTarget, kind == contracts.KindIntegrationAdopt:
		capability = work.Capabilities(contracts.CapabilityStoryBranches)
	case kind == contracts.KindCreateTaskBranch, kind == contracts.KindMergeTask:
		capability = work.Capabilities(contracts.CapabilityStoryBranches, contracts.CapabilityTaskBranches)
	case kind == contracts.KindTaskReport:
		// Read only and from text: any runner that plans with the model.
		capability = work.Capabilities(contracts.CapabilityAgileV1, contracts.ModelCapability(contracts.CapabilityPlanClaude, action.TaskReport.Model))
	case kind == contracts.KindResolveConflicts:
		// An agent in the worktree of the candidate, with the model of the
		// resolver.
		capability = work.Capabilities(contracts.CapabilityStoryBranches, contracts.CapabilityImplement, implementCapability(action.ResolveConflicts.Model))
	}
	round := t.view.Round
	itemID := fmt.Sprintf("%s-%s-r%d", t.view.ID, step, round)
	task := ""
	if u := t.task(); u != nil {
		task = u.ID
		itemID = fmt.Sprintf("%s-u%d-%s-r%d", t.view.ID, t.view.CurrentTask+1, step, round)
	} else {
		// The repair of the final stage keeps its evidence under its own unit.
		task = t.taskKey()
	}
	// A step retried in the same round gets an item of its own.
	if _, used := c.byItem[itemID]; used {
		base := itemID
		for n := 2; used; n++ {
			itemID = fmt.Sprintf("%s-%d", base, n)
			_, used = c.byItem[itemID]
		}
	}
	action.ExecutionID = t.view.ID
	action.StepID = step
	action.Round = round
	action.MaxCorrections = t.view.MaxCorrections
	action.Workspace = c.workspace(t)
	if kind == contracts.KindTaskReport {
		// The reporter works from text, in no checkout.
		action.Workspace = nil
	}
	if extra.operation != "" {
		// The integration of the idea works on its own candidate: its
		// checks run in a worktree of it.
		action.Workspace = t.integrationWorkspace(kind == "agent" || kind == "tool")
	}
	capability = withTaskBranches(capability, action)
	payload, err := json.Marshal(action)
	if err != nil {
		return err
	}
	err = c.queue.Enqueue(ctx, work.WorkItem{
		ID:               itemID,
		PhaseStepID:      step,
		Kind:             kind,
		InputGitCommit:   input,
		MaxAttempts:      itemMaxAttempts,
		OutputSchema:     schema,
		AffinityRunnerID: affinity,
		Capability:       capability,
		Payload:          payload,
	})
	if err != nil {
		return err
	}
	// The target of an agent is the commit it corrects, or the one it
	// reviews for a check; a new implementation has none.
	check, producer := t.flow.checks[step]
	target := input
	if kind == "agent" && extra.feedbackFrom == "" && !producer {
		target = ""
	}
	ex := extra
	ex.itemID, ex.stepID, ex.task, ex.kind, ex.round, ex.targetCommit, ex.createdAt = itemID, step, task, kind, round, target, c.clock()
	if producer {
		// Only the result of this run becomes the evidence of the check.
		ex.scope, ex.checkAttempt = check.Scope, t.flowStep(step).Runs
		scope := t.scope()
		if extra.gate != "" {
			scope = workflowdef.GateScope(extra.gate)
		}
		if scope == workflowdef.ScopeIntegration || scope == workflowdef.ScopePublish || extra.gate != "" {
			// The check runs again on the candidate of the integration,
			// of the publication of the unit or of the finalization of the idea.
			ex.scope, ex.checkAttempt = scope, t.scopeRuns(step, scope)+1
		}
		check.Scope = ex.scope
		t.setLedger(workflowdef.Start(t.ledger(), check, task, workflowdef.Run{WorkItemID: itemID, Attempt: ex.checkAttempt, Commit: target},
			t.flow.hashes[check.ID], ex.createdAt))
	}
	t.attempts = append(t.attempts, &ex)
	c.byItem[itemID] = t.view.ID
	return nil
}

// withTaskBranches adds CapabilityTaskBranches to capability when the action
// works with the branch of a Task: it publishes into one (IntoBranch) or runs
// in the worktree of a Subtask that starts from one (ParentBranch). A runner
// without it ignores those fields and would work on the branch of the story,
// so it must never get the action, whatever its kind.
func withTaskBranches(capability string, action contracts.RunnerAction) string {
	into := action.PublishTask != nil && action.PublishTask.IntoBranch != ""
	parent := action.Workspace != nil && action.Workspace.Task != nil && action.Workspace.Task.ParentBranch != ""
	if !into && !parent {
		return capability
	}
	return work.Capabilities(capability, contracts.CapabilityTaskBranches)
}

// viewLocked joins task state with the queue state of each execution. A work
// item that failed silently (lease expired with no attempts left) blocks the
// task here.
func (c *Circuit) viewLocked(ctx context.Context, t *execution) contracts.ExecutionView {
	c.reconcileReports(ctx, t)
	view := t.view
	view.Attempts = make([]contracts.AttemptView, 0, len(t.attempts))
	for _, ex := range t.attempts {
		ev := contracts.AttemptView{
			WorkItemID:   ex.itemID,
			StepID:       ex.stepID,
			Task:         ex.task,
			Operation:    ex.operation,
			Kind:         ex.kind,
			Round:        ex.round,
			TargetCommit: ex.targetCommit,
			Outcome:      ex.outcome,
			Output:       ex.output,
			ErrorKind:    ex.errorKind,
			Message:      ex.message,
			FeedbackFrom: ex.feedbackFrom,
			PromptRef:    ex.promptRef,
			PromptSha256: ex.promptSha256,
			CreatedAt:    ex.createdAt,
			EndedAt:      ex.endedAt,
		}
		if item, err := c.queue.Get(ctx, ex.itemID); err == nil {
			ev.Status = strings.ToLower(string(item.Status))
			ev.RunnerID = item.RunnerID
			ev.Attempt = item.AttemptCount
			if ex.kind == contracts.KindTaskReport {
				// Reconciled by reconcileReports before the view is built.
			} else if ex.phase == phaseSyncTarget {
				if item.Status == work.ItemFailed && ex.errorKind == "" && t.awaitsSync(ex) {
					ev.ErrorKind = "lease_expired"
					c.syncStopped(ctx, t, ex, contracts.SyncFailed, ex.stepID+" failed: lease expired with no attempts left", "")
					_ = c.save(ctx, t)
				}
			} else if ex.operation != "" {
				// The integration of the idea fails; the task, which
				// ended, is left as it is.
				if item.Status == work.ItemFailed && ex.errorKind == "" && t.awaitsIntegration(ex) {
					ev.ErrorKind = "lease_expired"
					c.integrationItemFailed(ctx, t, ex, ex.stepID+" failed: lease expired with no attempts left", "")
					_ = c.save(ctx, t)
				}
			} else if item.Status == work.ItemFailed && ex.errorKind == "" && isActive(view.Status) {
				ev.ErrorKind = "lease_expired"
				view.Status = contracts.ExecutionBlockedFailure
				view.BlockedReason = ex.stepID + " failed: lease expired with no attempts left"
				if ex.task != "" {
					view.BlockedReason = taskPrefix(t) + view.BlockedReason
					t.failTask()
				}
				if st := t.flowStep(t.ownerStep(ex)); st != nil {
					st.Status = string(workflowdef.StepFailed)
				}
				t.view.Status, t.view.BlockedReason = view.Status, view.BlockedReason
				_ = c.save(ctx, t)
			}
		}
		view.Attempts = append(view.Attempts, ev)
	}
	view.Tasks = slices.Clone(t.view.Tasks)
	for i := range view.Tasks {
		if p := view.Tasks[i].Publication; p != nil {
			pub := *p
			view.Tasks[i].Publication = &pub
		}
		// The snapshot lives in the request; a unit without one predates
		// the selection policy.
		view.Tasks[i].Selection, view.Tasks[i].Legacy = nil, true
		if i < len(t.req.Tasks) && t.req.Tasks[i].Selection != nil {
			sel := *t.req.Tasks[i].Selection
			view.Tasks[i].Selection, view.Tasks[i].Legacy = &sel, sel.Legacy
		}
		view.Tasks[i].Budget = t.budgetOf(i).view()
	}
	view.ParentTasks = slices.Clone(t.view.ParentTasks)
	for i := range view.ParentTasks {
		if m := view.ParentTasks[i].Merge; m != nil {
			merge := *m
			view.ParentTasks[i].Merge = &merge
		}
	}
	if f := t.view.FinalTask; f != nil {
		task := *f
		if f.Publication != nil {
			pub := *f.Publication
			task.Publication = &pub
		}
		view.FinalTask = &task
	}
	if f := t.view.Finalization; f != nil {
		fin := *f
		view.Finalization = &fin
	}
	if in := t.view.StoryIntegration; in != nil {
		integration := cloneIntegration(*in)
		view.StoryIntegration = &integration
	}
	view.Sync = cloneSync(t.view.Sync)
	if t.view.Pause != nil {
		p := *t.view.Pause
		view.Pause = &p
	}
	view.PauseHistory = slices.Clone(t.view.PauseHistory)
	if t.view.IntegrationState != nil {
		in := *t.view.IntegrationState
		view.IntegrationState = &in
	}
	view.Checks, view.CheckAttempts, view.Events = slices.Clone(t.view.Checks), slices.Clone(t.view.CheckAttempts), slices.Clone(t.view.Events)
	view.BudgetEvents, view.Findings = slices.Clone(t.view.BudgetEvents), slices.Clone(t.view.Findings)
	if t.view.Flow != nil {
		f := *t.view.Flow
		f.Steps = slices.Clone(f.Steps)
		view.Flow = &f
	}
	return view
}

func isActive(status string) bool {
	switch status {
	case contracts.ExecutionImplementing, contracts.ExecutionTesting, contracts.ExecutionCorrecting, contracts.ExecutionIntegrating, contracts.ExecutionPublishing:
		return true
	}
	return false
}

func diagnostics(out *contracts.ToolOutput) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Command: %s\nExit code: %d\nClassification: %s\n", strings.Join(out.Command, " "), out.ExitCode, out.Classification)
	if out.LogsRef != "" {
		fmt.Fprintf(&b, "Full logs: %s\n", out.LogsRef)
	}
	b.WriteString("\n")
	b.WriteString(out.Diagnostic)
	return b.String()
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// ExecutionOfItem returns the id of the task that owns a work item, or "" when
// the item is not a task item.
func (c *Circuit) ExecutionOfItem(workItemID string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.byItem[workItemID]
}

// SetBranchTaken sets the reporter of the branch names held outside the
// tasks, consulted when a task asks for a name. fn must not block.
func (c *Circuit) SetBranchTaken(fn func(name string) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.branchTaken = fn
}

// SetStoryBranchRecorder sets what is called when the runner reports the
// branch of an idea it created for a task (effective name, target and the
// exact commit it started from). If it fails the report is not applied and
// the runner repeats it.
func (c *Circuit) SetStoryBranchRecorder(fn func(ctx context.Context, storyBranchID string, created contracts.StoryBranchCreated) error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.storyBranch = fn
}

// SetTaskBranchRecorder sets what is called when the runner reports the
// branch of a unit it created (effective name and the published tip of the
// idea it started from). If it fails the report is not applied and the
// runner repeats it.
func (c *Circuit) SetTaskBranchRecorder(fn func(ctx context.Context, storyBranchID, executionID, taskID string, created contracts.TaskBranchCreated) error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.taskBranch = fn
}

// validateLifecycle checks the fields that depend on the lifecycle of a
// request: a task with a branch per idea never integrates by itself and
// needs the branch the server reserved for it; only it can switch off the
// checks of the publish_unit gate.
func validateLifecycle(req contracts.CreateExecutionRequest, lifecycle string) error {
	switch lifecycle {
	case contracts.LifecycleLegacyIntegrate:
		if req.StoryBranchID != "" {
			return fmt.Errorf("%w: idea_branch_id requires the %s lifecycle", ErrInvalid, contracts.LifecycleStoryBranchV1)
		}
		if req.UrgentSkipPublishChecks {
			return fmt.Errorf("%w: urgent_skip_publish_checks requires the %s lifecycle", ErrInvalid, contracts.LifecycleStoryBranchV1)
		}
	case contracts.LifecycleStoryBranchV1:
		switch {
		case req.Spec == "":
			return fmt.Errorf("%w: the %s lifecycle requires a spec", ErrInvalid, lifecycle)
		case req.StoryBranchID == "":
			return fmt.Errorf("%w: the %s lifecycle requires idea_branch_id", ErrInvalid, lifecycle)
		case req.Integrate:
			return fmt.Errorf("%w: the %s lifecycle does not integrate by itself", ErrInvalid, lifecycle)
		}
	default:
		return fmt.Errorf("%w: unknown lifecycle %q", ErrInvalid, req.Lifecycle)
	}
	return nil
}

// uniqueBranchLocked returns name, or name_2, name_3… when another task
// already works on it or the branch is held outside the tasks: a task
// executed again after a failure must not reuse the branch of the previous
// one, which the runner would take as it is.
func (c *Circuit) uniqueBranchLocked(name string) string {
	used := map[string]bool{}
	for _, t := range c.executions {
		used[t.view.Branch] = true
	}
	taken := func(candidate string) bool {
		return used[candidate] || (c.branchTaken != nil && c.branchTaken(candidate))
	}
	candidate := name
	for n := 2; taken(candidate); n++ {
		candidate = fmt.Sprintf("%s_%d", name, n)
	}
	return candidate
}

// unit returns the current unit of development, or nil for a task without
// units and in the final stage.
func (t *execution) task() *contracts.ExecutionTaskView {
	if t.view.Flow != nil && t.view.Flow.Stage == string(workflowdef.StageFinal) {
		return nil
	}
	if t.view.CurrentTask < 0 || t.view.CurrentTask >= len(t.view.Tasks) {
		return nil
	}
	return &t.view.Tasks[t.view.CurrentTask]
}

// failTask marks the current unit as failed.
func (t *execution) failTask() {
	if u := t.task(); u != nil {
		u.Status = contracts.TaskFailed
	}
}

// models lists every distinct model the task runs agents with: the model
// each agent step of the flow resolves to in each unit (the model of the
// unit, of the task for a unit without one, or the one fixed by the step).
func (t *execution) models() []string {
	var out []string
	add := func(m string) {
		if !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	tasks := t.view.Tasks
	if len(tasks) == 0 {
		tasks = []contracts.ExecutionTaskView{{}}
	}
	for i, u := range tasks {
		taskModel, complexity := u.Model, ""
		if i < len(t.view.Tasks) {
			taskModel, _ = t.taskChoice(i)
		}
		if taskModel == "" {
			taskModel = t.req.Model
		}
		if i < len(t.req.Tasks) {
			complexity = t.req.Tasks[i].Complexity
		}
		for _, s := range t.flow.def.Task {
			if s.Kind == workflowdef.KindAgent {
				add(s.ModelFor(taskModel, complexity))
			}
		}
	}
	for _, s := range t.flow.def.Final {
		if s.Kind == workflowdef.KindAgent {
			add(s.ModelFor(t.req.Model, ""))
		}
	}
	if len(out) == 0 {
		add(t.req.Model)
	}
	return out
}

// implementCapability is the capability to run every one of models. The CLI
// default model ("") requires nothing, as before units.
func implementCapability(models ...string) string {
	var caps []string
	for _, m := range models {
		if m != "" {
			caps = append(caps, contracts.ModelCapability(contracts.CapabilityImplement, m))
		}
	}
	return work.Capabilities(caps...)
}

// enforcementCapabilities are the capabilities a runner must announce to run
// the selections pinned in the units. They bind only the agent steps of the
// unit stage that take the model of the unit selection (model: unit): steps
// with a model fixed by the flow, the final stage and agents outside the
// units are not governed by the selection. The first agent item needs those
// of every unit (the runner owns the worktree of all); the others, those of
// the unit the step runs as (see taskIndexFor). Legacy units require none.
func (t *execution) enforcementCapabilities(stepID string, first bool) string {
	var caps []string
	if first {
		for _, s := range t.flow.def.Task {
			if s.Kind == workflowdef.KindAgent {
				for i := range t.req.Tasks {
					caps = append(caps, t.selectionCapabilities(s, i)...)
				}
			}
		}
		return work.Capabilities(caps...)
	}
	if s, stage, ok := t.flow.def.Step(stepID); ok && stage == workflowdef.StageTask && s.Kind == workflowdef.KindAgent {
		if i, ok := t.taskIndexFor(s); ok {
			caps = t.selectionCapabilities(s, i)
		}
	}
	return work.Capabilities(caps...)
}

// selectionCapabilities are the capabilities the selection of unit i
// requires when the step takes its model from it.
func (t *execution) selectionCapabilities(s workflowdef.Step, i int) []string {
	if i >= len(t.req.Tasks) {
		return nil
	}
	if _, fixed := s.FixedModel(t.req.Tasks[i].Complexity); fixed {
		return nil
	}
	return contracts.RequiredCapabilities(t.req.Tasks[i].Selection)
}

// taskPrefix names the current unit in a blocked reason ("" without units).
func taskPrefix(t *execution) string {
	u := t.task()
	if u == nil {
		return ""
	}
	return fmt.Sprintf("unit %d/%d (%s): ", t.view.CurrentTask+1, len(t.view.Tasks), u.Title)
}

// pinSelections makes the selection snapshot of each unit the reference of
// what it runs with: a unit of the policy takes the model, the effort and the
// complexity of its snapshot, whatever the rest of the request carries, and
// cannot be created unless its selection is ready. The snapshot records the
// agent steps of the unit stage whose model the flow fixes, which override
// the selection. Units without a snapshot (tasks that predate the policy)
// and legacy snapshots (plans run as planned) keep their model and effort.
// The snapshot is never changed afterwards: publishing another policy
// version does not touch a task already created.
func pinSelections(tasks []contracts.ExecutionTask, def workflowdef.Definition) ([]contracts.ExecutionTask, error) {
	out := slices.Clone(tasks)
	for i := range out {
		pinned, err := pinSelection(out[i], def)
		if err != nil {
			return nil, fmt.Errorf("%w: unit %d (%s): %v", ErrInvalid, i+1, out[i].ID, err)
		}
		out[i] = pinned
	}
	return out, nil
}

// pinSelection pins the selection of one unit as pinSelections does for
// each unit of a task; a correction unit is pinned the same way when it is
// appended (reopenWithCorrection). A unit without a snapshot is returned as
// it is.
func pinSelection(u contracts.ExecutionTask, def workflowdef.Definition) (contracts.ExecutionTask, error) {
	if u.Selection == nil {
		return u, nil
	}
	sel := *u.Selection
	if !sel.Legacy {
		if sel.Status != contracts.SelectionReady {
			return u, fmt.Errorf("its selection is %s and cannot run", sel.Status)
		}
		if sel.Model == "" {
			return u, errors.New("its selection assigns no model")
		}
		u.Model, u.Effort = sel.Model, sel.Effort
		if sel.Complexity != "" {
			u.Complexity = sel.Complexity
		}
	}
	sel.StepOverrides = def.TaskModelOverrides(u.Complexity)
	u.Selection = &sel
	return u, nil
}

// taskChoice is the model and the effort unit i runs with: those of its
// pinned selection, or the ones planned for a legacy unit ("" model: the
// model of the task).
func (t *execution) taskChoice(i int) (model, effort string) {
	if i < len(t.req.Tasks) {
		if sel := t.req.Tasks[i].Selection; sel != nil && !sel.Legacy {
			return sel.Model, sel.Effort
		}
	}
	return t.view.Tasks[i].Model, t.view.Tasks[i].Effort
}

// taskEnforcement are the limits the runner imposes on an agent step of unit
// i: those of its pinned selection, nil for a legacy unit and for a step whose
// model the flow fixes (it is not governed by the selection, see
// selectionCapabilities). The invocation gets the balance of the budget of the
// unit that earlier invocations left, with the extensions people granted (see
// budgetOf); a spent balance still yields the minimum cap and limit of
// EnforcementFor. Refusing to launch without balance and pausing belong to
// the budget cut of the circuit (holdForBudget).
func (t *execution) taskEnforcement(step workflowdef.Step, i int) *contracts.AgentEnforcement {
	if i >= len(t.req.Tasks) || t.req.Tasks[i].Selection == nil {
		return nil
	}
	if _, fixed := step.FixedModel(t.req.Tasks[i].Complexity); fixed {
		return nil
	}
	sel := t.req.Tasks[i].Selection
	b := t.budgetOf(i)
	return contracts.EnforcementFor(sel, sel.Budget.MaxCostUSD+b.extraUSD-b.spentUSD,
		time.Duration(sel.Budget.MaxMinutes+b.extraMinutes)*time.Minute-b.elapsed)
}

// taskSpent is what the agent executions of the unit have spent so far: the
// cost and the time of their outputs (a delivery or the metrics of a failed
// run). A run that reported no cost because it was killed counts the cost cap
// it ran with.
func (t *execution) taskSpent(taskID string) (usd float64, elapsed time.Duration) {
	for _, ex := range t.attempts {
		if ex.task != taskID || ex.kind != "agent" || len(ex.output) == 0 {
			continue
		}
		var m contracts.FailureMetrics // the fields of AgentOutput have the same names
		if json.Unmarshal(ex.output, &m) != nil {
			continue
		}
		if m.CostUSD != nil {
			usd += *m.CostUSD
		} else {
			usd += m.CostCapUSD
		}
		elapsed += time.Duration(m.DurationMS) * time.Millisecond
	}
	return usd, elapsed
}

func taskViews(tasks []contracts.ExecutionTask) []contracts.ExecutionTaskView {
	if len(tasks) == 0 {
		return nil
	}
	views := make([]contracts.ExecutionTaskView, 0, len(tasks))
	seen := map[string]bool{}
	for i, u := range tasks {
		id := u.ID
		if id == "" || seen[id] {
			id = fmt.Sprintf("unit_%d", i+1)
		}
		seen[id] = true
		views = append(views, contracts.ExecutionTaskView{ID: id, Title: u.Title, ParentTaskID: u.ParentTaskID, Model: u.Model, Effort: u.Effort, Status: contracts.TaskPending})
	}
	return views
}
