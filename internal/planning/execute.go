package planning

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"dor/internal/circuit"
	"dor/internal/gitname"
	"dor/internal/registry"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/workflowdef"
	"dor/internal/workflows"
	"dor/pkg/contracts"
)

// Tasks creates and reads the development tasks that implement approved
// plans. The circuit implements it.
type Executions interface {
	Create(ctx context.Context, req contracts.CreateExecutionRequest) (contracts.ExecutionView, error)
	Get(ctx context.Context, id string) (contracts.ExecutionView, error)
	// WaitingHuman tells, without building the view, whether a task waits for
	// a person.
	WaitingHuman(id string) bool
	// ExecutionOfItem returns the task that owns a work item, or "".
	ExecutionOfItem(workItemID string) string
	// PinnedFlow returns the flow pinned in a task, nil if it has none.
	PinnedFlow(id string) (*contracts.FlowRef, error)
	// Respond applies the response of a person to a task waiting for one.
	Respond(ctx context.Context, id string, resp contracts.ExecutionHumanResponse) (contracts.ExecutionView, error)
	// Replan continues a task waiting for a new plan with the approved one;
	// Supersede closes it for the task by.
	Replan(ctx context.Context, id, spec string, tasks []contracts.ExecutionTask, said ...contracts.StoryContext) (contracts.ExecutionView, error)
	Supersede(ctx context.Context, id, by string) (contracts.ExecutionView, error)
	// PrepareIntegration starts the integration operation of the idea of
	// a task that ended with the idea ready to integrate; PublishIntegration
	// publishes its checked candidate into the target and
	// CancelIntegration cancels it.
	PrepareIntegration(ctx context.Context, id string, req circuit.IntegrationRequest) (contracts.ExecutionView, error)
	PublishIntegration(ctx context.Context, id string, req circuit.IntegrationPublishRequest) (contracts.ExecutionView, error)
	CancelIntegration(ctx context.Context, id, op string) (contracts.ExecutionView, error)
	// OverrideIntegration accepts the candidate of a failed integration
	// operation although checks of its gate failed.
	OverrideIntegration(ctx context.Context, id string, req circuit.IntegrationOverrideRequest) (contracts.ExecutionView, error)
	// AppendCorrectionTask starts the correction of the finished task of an
	// idea whose integration failed: the target is merged into the branch of
	// the idea and then the unit is appended.
	AppendCorrectionTask(ctx context.Context, id string, req circuit.CorrectionRequest) (contracts.ExecutionView, error)
	// RespondIntegration applies the decision of a person to the paused
	// resolution of the conflicts of an integration operation.
	RespondIntegration(ctx context.Context, id, op string, resp contracts.IntegrationResponse) (contracts.ExecutionView, error)
	// SetUrgentSkip switches the checks of the publish_unit gate off or on
	// for the units the task publishes from then on.
	SetUrgentSkip(ctx context.Context, id string, enabled bool, by string) (contracts.ExecutionView, error)
	// ReconcileIntegrations applies what a restart left pending in the
	// integration operations of ideas.
	ReconcileIntegrations(ctx context.Context) error
}

// SetExecutions enables Execute. Call it before serving.
func (s *Service) SetExecutions(t Executions) { s.executions = t }

// Flows pins the flow an idea runs. The flows service implements it.
type Flows interface {
	PinStoryWorkflow(ctx context.Context, storyID string) (contracts.FlowRef, error)
	// PinSkill pins a published prompt version (key@version).
	PinSkill(ctx context.Context, ref string) (contracts.PinnedPrompt, error)
}

// SetFlows makes Execute pin the flow of the idea (idea > notebook > global
// default) in its task. Without it the task runs the built-in flow of the
// circuit, without tests. Call it before serving.
func (s *Service) SetFlows(f Flows) { s.flows = f }

// Execute starts the implementation of the approved plan: a development task
// whose spec is that plan, run by an agent on a runner that can run model,
// followed by an implementation run. The idea becomes IMPLEMENTING. An idea
// whose implementation failed may be executed again (new branch, new run);
// one that is implementing or delivered may not.
func (s *Service) Execute(ctx context.Context, storyID string, req contracts.ExecuteRequest) (contracts.ExecutionView, error) {
	if s.executions == nil {
		return contracts.ExecutionView{}, conflictf("task execution is not enabled")
	}
	var execution contracts.ExecutionView
	err := s.tx(ctx, func(q *db.Queries) error {
		story, err := lockStory(ctx, q, storyID)
		if err != nil {
			return err
		}
		if req.ResumeFailedItem != "" {
			if req.Model != "" {
				return conflictf("recovery preserves the pinned model; do not supply a new model")
			}
			execution, err = s.resumeImplementation(ctx, q, story, req.ResumeFailedItem)
			return err
		}
		if story.ApprovedPlanVersion == nil || (story.Status != contracts.StoryApproved && story.Status != contracts.StoryImplementationFailed) {
			switch story.Status {
			case contracts.StoryImplementing:
				return conflictf("the plan is already being executed (task %s)", story.ExecutionID)
			case contracts.StoryPaused:
				return conflictf("the execution of the plan waits for a person (task %s)", story.ExecutionID)
			case contracts.StoryDelivered:
				return conflictf("the plan was already delivered (task %s)", story.ExecutionID)
			case contracts.StoryReadyToIntegrate, contracts.StoryIntegrating, contracts.StoryIntegrated:
				return conflictf("the plan was already implemented on its branch (task %s, %s)", story.ExecutionID, story.Status)
			}
			return conflictf("only an approved plan can be executed")
		}
		model := req.Model
		if model == "" {
			model = story.Model
		}
		if err := s.checkModel(model); err != nil {
			return err
		}
		// An idea approved before implementations were followed may still
		// have a task of its own.
		if story.Status == contracts.StoryApproved && story.ExecutionID != "" {
			prev, err := s.executions.Get(ctx, story.ExecutionID)
			if err == nil && !strings.HasPrefix(prev.Status, "BLOCKED") && prev.Status != contracts.ExecutionSuperseded {
				return conflictf("the plan is already being executed (task %s, %s)", prev.ID, prev.Status)
			}
			if err != nil && !errors.Is(err, circuit.ErrNotFound) {
				return err
			}
		}
		execution, err = s.launch(ctx, q, story, model, req.UrgentSkipPublishChecks, req.AcceptBaseChange, nil)
		return err
	})
	return execution, err
}

// launch creates the task that implements the approved plan of a locked
// idea with model, and its implementation run; the idea becomes
// IMPLEMENTING. A task with code gets the lifecycle with a branch per idea
// (contracts.LifecycleStoryBranchV1): its branch forge/<idea> is reserved here
// and created by the runner from the exact tip of the target branch, which is
// never modified; urgentSkip starts it with the checks of the publish_unit
// gate switched off. A task without code keeps the legacy lifecycle.
// inherited is what people said while the execution it replaces ran.
func (s *Service) launch(ctx context.Context, q *db.Queries, story db.Story, model string, urgentSkip, acceptBase bool, inherited *contracts.StoryContext) (contracts.ExecutionView, error) {
	storyID := story.ID
	plan, err := q.GetPlanVersion(ctx, db.GetPlanVersionParams{StoryID: storyID, Version: *story.ApprovedPlanVersion})
	if err != nil {
		if store.IsNoRows(err) {
			return contracts.ExecutionView{}, conflictf("the approved plan version is missing")
		}
		return contracts.ExecutionView{}, err
	}
	// The units of the task, with every restriction of the selection policy.
	tasks, models, warnings, err := s.planExecutionTasks(ctx, q, plan, model)
	if err != nil {
		return contracts.ExecutionView{}, err
	}
	// The flow is pinned now: later edits never change a running task. Its
	// agent steps may fix models of their own.
	flow, err := s.pinFlow(ctx, storyID)
	if err != nil {
		return contracts.ExecutionView{}, err
	}
	risk, err := s.resolveRisk(ctx, q, story, plan.ProposedRisk, flow)
	if err != nil {
		return contracts.ExecutionView{}, err
	}
	models = flowModels(flow, tasks, model, models)
	for _, m := range models {
		if err := s.checkRunnable(ctx, q, contracts.CapabilityImplement, m); err != nil {
			return contracts.ExecutionView{}, err
		}
	}
	if err := s.checkRunnableAll(ctx, q, contracts.CapabilityImplement, models, requiredCapabilities(tasks)); err != nil {
		return contracts.ExecutionView{}, err
	}
	// The code is the repo_path of the idea or the primary source
	// repository of its notebook; with neither, the runner works on the
	// repository it runs in.
	src, err := codeOf(ctx, q, story)
	if err != nil {
		return contracts.ExecutionView{}, err
	}
	baseRef := src.Branch
	if baseRef == "" {
		baseRef = "HEAD"
	}
	// The branch of the task comes from the branch proposed by the
	// planner or else from the title; with neither, the circuit names
	// it after the task.
	// NOTE: the title/branch proposal piggybacks on the planner round for now.
	// If ideas are restructured (e.g. an idea tree), move this proposal to
	// wherever ideas are created or reorganized.
	now := s.now()
	branch := gitname.BranchName(plan.ProposedBranch, now)
	if branch == "" {
		branch = gitname.BranchName(story.Title, now)
	}
	lifecycle, storyBranchID := contracts.LifecycleLegacyIntegrate, ""
	if src.hasCode() {
		lifecycle, storyBranchID = contracts.LifecycleStoryBranchV1, newID("IB")
	}
	if urgentSkip && lifecycle != contracts.LifecycleStoryBranchV1 {
		return contracts.ExecutionView{}, invalidf("urgent_skip_publish_checks only applies to an idea with code: units are not published without it")
	}
	// The branch of the idea is only created from the commit the plan was
	// written against, unless a person accepted the change of the base.
	expectedBase := ""
	if lifecycle == contracts.LifecycleStoryBranchV1 && !acceptBase {
		if pr, err := q.GetRun(ctx, plan.RunID); err == nil {
			expectedBase = pr.BaseCommit
		} else if !store.IsNoRows(err) {
			return contracts.ExecutionView{}, err
		}
	}
	var resolver, reporter *contracts.AgentRole
	if lifecycle == contracts.LifecycleStoryBranchV1 {
		if resolver, err = s.conflictResolver(ctx); err != nil {
			return contracts.ExecutionView{}, err
		}
		if reporter, err = s.taskReporter(ctx); err != nil {
			return contracts.ExecutionView{}, err
		}
	}
	said, err := storyContext(ctx, q, storyID)
	if err != nil {
		return contracts.ExecutionView{}, err
	}
	execution, err := s.executions.Create(ctx, contracts.CreateExecutionRequest{
		StoryContext:      &said,
		InheritedContext:  inherited,
		RepoPath:          src.RepoPath,
		RepoURL:           src.RepoURL,
		ContextRepos:      src.Context,
		BaseRef:           baseRef,
		Spec:              plan.PlanMd,
		StorySummary:      storySummary(story.Title, plan.Summary),
		Model:             model,
		StoryID:           storyID,
		Integrate:         lifecycle == contracts.LifecycleLegacyIntegrate && src.hasCode(),
		Branch:            branch,
		Tasks:             tasks,
		Flow:              flow,
		Risk:              risk,
		Lifecycle:         lifecycle,
		StoryBranchID:     storyBranchID,
		ConflictResolver:  resolver,
		TaskReporter:      reporter,
		StoryExpectedBase: expectedBase,

		UrgentSkipPublishChecks: urgentSkip,
		UrgentSkipBy:            urgentSkipActor,
	})
	if errors.Is(err, circuit.ErrInvalid) {
		return contracts.ExecutionView{}, invalidf("%v", err)
	}
	if err != nil {
		return contracts.ExecutionView{}, err
	}
	if storyBranchID != "" {
		if err := s.reserveStoryBranch(ctx, q, storyBranchID, story.ID, execution, baseRef, urgentSkip, now); err != nil {
			return contracts.ExecutionView{}, err
		}
	}
	if err := s.startImplementation(ctx, q, story, execution, flow, plan.PlanMd, model, warnings, now); err != nil {
		return contracts.ExecutionView{}, err
	}
	return execution, nil
}

// startImplementation records the run that follows task and moves the idea
// to IMPLEMENTING with it.
func (s *Service) startImplementation(ctx context.Context, q *db.Queries, story db.Story, execution contracts.ExecutionView, flow *contracts.FlowRef, spec, model string, warnings []string, now time.Time) error {
	run, err := s.insertImplementationRun(ctx, q, story, execution, flow, spec, warnings, now)
	if err != nil {
		return err
	}
	p := storyParams(story)
	if err := transitionImplementation(&p, contracts.StoryImplementing, "", now); err != nil {
		return err
	}
	p.LastRunID = run.ID
	if err := q.UpdateStory(ctx, p); err != nil {
		return err
	}
	return q.SetStoryExecution(ctx, db.SetStoryExecutionParams{ID: story.ID, ExecutionID: execution.ID, ExecutionModel: model, UpdatedAt: now})
}

// executionTasks turns the units of the approved plan into the units of the task
// and pins in each one its selection snapshot (snaps, by unit id; see
// selectionSnapshots). A unit of the selection policy runs with the model
// and effort of its selection or not at all: it must be ready, and its model
// allowed. A legacy unit (no snapshot, or a legacy one) without a model, or
// with one that is not allowed, uses model (the model of the execution) and
// leaves a warning for the report; its legacy snapshot records the model it
// ends up with. models lists every distinct model of the task, model first.
func (s *Service) executionTasks(plan []contracts.PlanTask, model string, snaps map[string]*contracts.SelectionSnapshot) (tasks []contracts.ExecutionTask, models, warnings []string, err error) {
	models = []string{model}
	if len(plan) > 0 {
		models = nil
	}
	for i, u := range plan {
		snap := snaps[u.ID]
		m, effort := u.Model, u.Effort
		if snap != nil && !snap.Legacy {
			if snap.Status != contracts.SelectionReady {
				return nil, nil, nil, conflictf("unit %d (%s): its selection is %s and cannot run", i+1, u.ID, snap.Status)
			}
			if err := s.checkModel(snap.Model); err != nil {
				return nil, nil, nil, conflictf("unit %d (%s): the model %q assigned by the selection policy is not allowed: %v", i+1, u.ID, snap.Model, err)
			}
			m, effort = snap.Model, snap.Effort
		} else {
			if m != "" && s.checkModel(m) != nil {
				warnings = append(warnings, fmt.Sprintf("unidad %d (%s): el modelo %q no está permitido; se usa %q", i+1, u.Title, m, model))
				m = ""
			}
			if m == "" {
				m = model
			}
			if snap != nil {
				pinned := *snap
				pinned.Model, pinned.Effort = m, effort
				snap = &pinned
			}
		}
		if !slices.Contains(models, m) {
			models = append(models, m)
		}
		et := contracts.ExecutionTask{ID: u.ID, Title: u.Title, Spec: taskSpec(u), Model: m, Effort: effort, Complexity: u.Complexity, Selection: snap}
		if u.Parent != nil {
			et.ParentTaskID, et.ParentTitle = u.Parent.ID, u.Parent.Title
		}
		tasks = append(tasks, et)
	}
	return tasks, models, warnings, nil
}

// taskSpec is the .md the agent of a leaf of the plan (a task without
// subtasks, or a subtask) works from: its title, goal, scope, acceptance
// criteria, what is in and out of scope, entry points and the decisions
// already taken, and for a subtask the title and goal of its task. The agent
// gets nothing else of the plan.
func taskSpec(u contracts.PlanTask) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", u.Title)
	if p := u.Parent; p != nil {
		fmt.Fprintf(&b, "Subtask of the task %q", p.Title)
		if p.Goal != "" {
			fmt.Fprintf(&b, ", whose goal is: %s", p.Goal)
		}
		b.WriteString("\n\n")
	}
	if u.Goal != "" {
		fmt.Fprintf(&b, "Goal: %s\n\n", u.Goal)
	}
	if u.ScopeMarkdown != "" {
		fmt.Fprintf(&b, "## Scope\n\n%s\n\n", u.ScopeMarkdown)
	}
	if a := u.Assessment; a != nil {
		if o := strings.TrimSpace(a.Outcome); o != "" {
			fmt.Fprintf(&b, "## Expected outcome\n\n%s\n\n", o)
		}
		for _, sec := range []struct {
			title string
			items []string
		}{
			{"Acceptance criteria", a.AcceptanceCriteria},
			{"In scope", a.InScope},
			{"Out of scope", a.OutOfScope},
			{"Entry points", a.EntryPoints},
			{"Decisions already taken", a.FixedDecisions},
		} {
			writeList(&b, sec.title, sec.items)
		}
	}
	return strings.TrimSpace(b.String())
}

// writeList renders a section of bullets; nothing when there are none.
func writeList(b *strings.Builder, title string, items []string) {
	var lines []string
	for _, it := range items {
		if it = strings.TrimSpace(it); it != "" {
			lines = append(lines, "- "+strings.ReplaceAll(it, "\n", "\n  "))
		}
	}
	if len(lines) > 0 {
		fmt.Fprintf(b, "## %s\n\n%s\n\n", title, strings.Join(lines, "\n"))
	}
}

// conflictResolver fixes the conflict resolver of a task with a branch per
// idea: its role in the registry, with the model the server sets (or the
// default of the role) and its versioned prompt, pinned now so that every
// attempt runs with them. Without flows the runner uses its built-in prompt.
func (s *Service) conflictResolver(ctx context.Context) (*contracts.AgentRole, error) {
	role := registry.ConflictResolver
	if s.flows == nil {
		return role.Pin(s.cfg.ConflictResolverModel, nil), nil
	}
	p, err := s.flows.PinSkill(ctx, role.Prompt)
	if err != nil {
		return nil, conflictf("the prompt %s of the %s cannot be pinned: %v", role.Prompt, role.Name, err)
	}
	return role.Pin(s.cfg.ConflictResolverModel, &p), nil
}

// pinFlow pins the flow of the idea, nil when flows are not enabled.
func (s *Service) pinFlow(ctx context.Context, storyID string) (*contracts.FlowRef, error) {
	if s.flows == nil {
		return nil, nil
	}
	ref, err := s.flows.PinStoryWorkflow(ctx, storyID)
	switch {
	case errors.Is(err, workflows.ErrNotRunnable):
		return nil, fmt.Errorf("%w: %v", ErrFlowNotRunnable, err)
	case errors.Is(err, workflows.ErrConflict), errors.Is(err, workflows.ErrNotFound), errors.Is(err, workflows.ErrInvalid):
		return nil, conflictf("the flow of the idea cannot run: %v", err)
	case err != nil:
		return nil, err
	}
	return &ref, nil
}

// flowModels adds to models the ones the agent steps of the flow resolve to
// in each unit (a step may fix its own model), so that a runner able to run
// all of them is checked for before the task is created.
func flowModels(flow *contracts.FlowRef, tasks []contracts.ExecutionTask, model string, models []string) []string {
	if flow == nil {
		return models
	}
	def, err := workflowdef.Parse(flow.Definition)
	if err != nil {
		return models // the circuit rejects it with its reason
	}
	add := func(m string) {
		if !slices.Contains(models, m) {
			models = append(models, m)
		}
	}
	if len(tasks) == 0 {
		tasks = []contracts.ExecutionTask{{Model: model}}
	}
	for _, s := range def.Task {
		if s.Kind != workflowdef.KindAgent {
			continue
		}
		for _, u := range tasks {
			add(s.ModelFor(u.Model, u.Complexity))
		}
	}
	for _, s := range def.Final {
		if s.Kind == workflowdef.KindAgent {
			add(s.ModelFor(model, ""))
		}
	}
	return models
}

// resolveRisk gives the risk fixed in the task: the one proposed in the
// approved plan or, without it, the default of the closest notebook that sets
// one. It is empty when neither does; a flow that depends on the risk
// (a "risk:" in a "when" or a "required_when") cannot then run, and the
// creation is refused with the reason.
func (s *Service) resolveRisk(ctx context.Context, q *db.Queries, story db.Story, proposed string, flow *contracts.FlowRef) (string, error) {
	risk := proposed
	if risk == "" {
		r, err := q.ResolveSpaceRisk(ctx, story.SpaceID)
		switch {
		case store.IsNoRows(err):
		case err != nil:
			return "", err
		default:
			risk = r
		}
	}
	if risk != "" && !slices.Contains(contracts.RiskLevels, risk) {
		return "", invalidf("the risk %q is not one of %v", risk, contracts.RiskLevels)
	}
	if risk == "" && flow != nil {
		if def, err := workflowdef.Parse(flow.Definition); err == nil && def.UsesRisk() {
			return "", invalidf("the flow %s@%d depends on the risk of the task and none is set: set a default risk on the notebook or approve a plan that proposes one", flow.Name, flow.Version)
		}
	}
	return risk, nil
}

// storySummary is what the agents of the tasks know of the story: its title
// and goal (the summary of the approved plan).
func storySummary(title, goal string) string {
	title, goal = strings.TrimSpace(title), strings.TrimSpace(goal)
	if goal == "" {
		return title
	}
	return title + "\n\n" + goal
}

// taskReporter fixes the reporter of the Tasks of an execution with a branch
// per story: its role in the registry, with the model and the cost cap the
// server sets (haiku and 0.30 USD by default) and its versioned skill, pinned
// now so that every report runs with them. Without workflows the runner uses
// its built-in prompt.
func (s *Service) taskReporter(ctx context.Context) (*contracts.AgentRole, error) {
	role := registry.TaskReporter
	pinned := func(p *contracts.PinnedPrompt) *contracts.AgentRole {
		r := role.Pin(s.cfg.TaskReporterModel, p)
		r.MaxBudgetUSD = s.cfg.TaskReportBudgetUSD
		return r
	}
	if s.flows == nil {
		return pinned(nil), nil
	}
	p, err := s.flows.PinSkill(ctx, role.Prompt)
	if err != nil {
		return nil, conflictf("the skill %s of the %s cannot be pinned: %v", role.Prompt, role.Name, err)
	}
	return pinned(&p), nil
}
