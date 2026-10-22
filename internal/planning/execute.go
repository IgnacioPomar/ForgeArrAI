package planning

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"dor/internal/circuit"
	"dor/internal/workflows"
	"dor/internal/gitname"
	"dor/internal/registry"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// Tasks creates and reads the development tasks that implement approved
// plans. The circuit implements it.
type Tasks interface {
	Create(ctx context.Context, req contracts.CreateTaskRequest) (contracts.TaskView, error)
	Get(ctx context.Context, id string) (contracts.TaskView, error)
	// WaitingHuman tells, without building the view, whether a task waits for
	// a person.
	WaitingHuman(id string) bool
	// TaskOfItem returns the task that owns a work item, or "".
	TaskOfItem(workItemID string) string
	// PinnedFlow returns the flow pinned in a task, nil if it has none.
	PinnedFlow(id string) (*contracts.FlowRef, error)
	// Respond applies the response of a person to a task waiting for one.
	Respond(ctx context.Context, id string, resp contracts.TaskHumanResponse) (contracts.TaskView, error)
	// Replan continues a task waiting for a new plan with the approved one;
	// Supersede closes it for the task by.
	Replan(ctx context.Context, id, spec string, units []contracts.TaskUnit) (contracts.TaskView, error)
	Supersede(ctx context.Context, id, by string) (contracts.TaskView, error)
	// PrepareIntegration starts the integration operation of the idea of
	// a task that ended with the idea ready to integrate; PublishIntegration
	// publishes its checked candidate into the target and
	// CancelIntegration cancels it.
	PrepareIntegration(ctx context.Context, id string, req circuit.IntegrationRequest) (contracts.TaskView, error)
	PublishIntegration(ctx context.Context, id string, req circuit.IntegrationPublishRequest) (contracts.TaskView, error)
	CancelIntegration(ctx context.Context, id, op string) (contracts.TaskView, error)
	// OverrideIntegration accepts the candidate of a failed integration
	// operation although checks of its gate failed.
	OverrideIntegration(ctx context.Context, id string, req circuit.IntegrationOverrideRequest) (contracts.TaskView, error)
	// AppendCorrectionUnit starts the correction of the finished task of an
	// idea whose integration failed: the target is merged into the branch of
	// the idea and then the unit is appended.
	AppendCorrectionUnit(ctx context.Context, id string, req circuit.CorrectionRequest) (contracts.TaskView, error)
	// RespondIntegration applies the decision of a person to the paused
	// resolution of the conflicts of an integration operation.
	RespondIntegration(ctx context.Context, id, op string, resp contracts.IntegrationResponse) (contracts.TaskView, error)
	// SetUrgentSkip switches the checks of the publish_unit gate off or on
	// for the units the task publishes from then on.
	SetUrgentSkip(ctx context.Context, id string, enabled bool, by string) (contracts.TaskView, error)
	// ReconcileIntegrations applies what a restart left pending in the
	// integration operations of ideas.
	ReconcileIntegrations(ctx context.Context) error
}

// SetTasks enables Execute. Call it before serving.
func (s *Service) SetTasks(t Tasks) { s.tasks = t }

// Flows pins the flow an idea runs. The flows service implements it.
type Flows interface {
	PinIdeaWorkflow(ctx context.Context, ideaID string) (contracts.FlowRef, error)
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
func (s *Service) Execute(ctx context.Context, ideaID string, req contracts.ExecuteRequest) (contracts.TaskView, error) {
	if s.tasks == nil {
		return contracts.TaskView{}, conflictf("task execution is not enabled")
	}
	var task contracts.TaskView
	err := s.tx(ctx, func(q *db.Queries) error {
		idea, err := lockIdea(ctx, q, ideaID)
		if err != nil {
			return err
		}
		if req.ResumeFailedItem != "" {
			if req.Model != "" {
				return conflictf("recovery preserves the pinned model; do not supply a new model")
			}
			task, err = s.resumeImplementation(ctx, q, idea, req.ResumeFailedItem)
			return err
		}
		if idea.ApprovedPlanVersion == nil || (idea.Status != contracts.IdeaApproved && idea.Status != contracts.IdeaImplementationFailed) {
			switch idea.Status {
			case contracts.IdeaImplementing:
				return conflictf("the plan is already being executed (task %s)", idea.ExecutionID)
			case contracts.IdeaPaused:
				return conflictf("the execution of the plan waits for a person (task %s)", idea.ExecutionID)
			case contracts.IdeaDelivered:
				return conflictf("the plan was already delivered (task %s)", idea.ExecutionID)
			case contracts.IdeaReadyToIntegrate, contracts.IdeaIntegrating, contracts.IdeaIntegrated:
				return conflictf("the plan was already implemented on its branch (task %s, %s)", idea.ExecutionID, idea.Status)
			}
			return conflictf("only an approved plan can be executed")
		}
		model := req.Model
		if model == "" {
			model = idea.Model
		}
		if err := s.checkModel(model); err != nil {
			return err
		}
		// An idea approved before implementations were followed may still
		// have a task of its own.
		if idea.Status == contracts.IdeaApproved && idea.ExecutionID != "" {
			prev, err := s.tasks.Get(ctx, idea.ExecutionID)
			if err == nil && !strings.HasPrefix(prev.Status, "BLOCKED") && prev.Status != contracts.TaskSuperseded {
				return conflictf("the plan is already being executed (task %s, %s)", prev.ID, prev.Status)
			}
			if err != nil && !errors.Is(err, circuit.ErrNotFound) {
				return err
			}
		}
		task, err = s.launch(ctx, q, idea, model, req.UrgentSkipPublishChecks, req.AcceptBaseChange)
		return err
	})
	return task, err
}

// launch creates the task that implements the approved plan of a locked
// idea with model, and its implementation run; the idea becomes
// IMPLEMENTING. A task with code gets the lifecycle with a branch per idea
// (contracts.LifecycleIdeaBranchV1): its branch forge/<idea> is reserved here
// and created by the runner from the exact tip of the target branch, which is
// never modified; urgentSkip starts it with the checks of the publish_unit
// gate switched off. A task without code keeps the legacy lifecycle.
func (s *Service) launch(ctx context.Context, q *db.Queries, idea db.Story, model string, urgentSkip, acceptBase bool) (contracts.TaskView, error) {
	ideaID := idea.ID
	plan, err := q.GetPlanVersion(ctx, db.GetPlanVersionParams{StoryID: ideaID, Version: *idea.ApprovedPlanVersion})
	if err != nil {
		if store.IsNoRows(err) {
			return contracts.TaskView{}, conflictf("the approved plan version is missing")
		}
		return contracts.TaskView{}, err
	}
	// The units of the task, with every restriction of the selection policy.
	units, models, warnings, err := s.planTaskUnits(ctx, q, plan, model)
	if err != nil {
		return contracts.TaskView{}, err
	}
	// The flow is pinned now: later edits never change a running task. Its
	// agent steps may fix models of their own.
	flow, err := s.pinFlow(ctx, ideaID)
	if err != nil {
		return contracts.TaskView{}, err
	}
	risk, err := s.resolveRisk(ctx, q, idea, plan.ProposedRisk, flow)
	if err != nil {
		return contracts.TaskView{}, err
	}
	models = flowModels(flow, units, model, models)
	for _, m := range models {
		if err := s.checkRunnable(ctx, q, contracts.CapabilityImplement, m); err != nil {
			return contracts.TaskView{}, err
		}
	}
	if err := s.checkRunnableAll(ctx, q, contracts.CapabilityImplement, models, requiredCapabilities(units)); err != nil {
		return contracts.TaskView{}, err
	}
	// The code is the repo_path of the idea or the primary source
	// repository of its notebook; with neither, the runner works on the
	// repository it runs in.
	src, err := codeOf(ctx, q, idea)
	if err != nil {
		return contracts.TaskView{}, err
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
		branch = gitname.BranchName(idea.Title, now)
	}
	lifecycle, ideaBranchID := contracts.LifecycleLegacyIntegrate, ""
	if src.hasCode() {
		lifecycle, ideaBranchID = contracts.LifecycleIdeaBranchV1, newID("IB")
	}
	if urgentSkip && lifecycle != contracts.LifecycleIdeaBranchV1 {
		return contracts.TaskView{}, invalidf("urgent_skip_publish_checks only applies to an idea with code: units are not published without it")
	}
	// The branch of the idea is only created from the commit the plan was
	// written against, unless a person accepted the change of the base.
	expectedBase := ""
	if lifecycle == contracts.LifecycleIdeaBranchV1 && !acceptBase {
		if pr, err := q.GetRun(ctx, plan.RunID); err == nil {
			expectedBase = pr.BaseCommit
		} else if !store.IsNoRows(err) {
			return contracts.TaskView{}, err
		}
	}
	var resolver *contracts.AgentRole
	if lifecycle == contracts.LifecycleIdeaBranchV1 {
		if resolver, err = s.conflictResolver(ctx); err != nil {
			return contracts.TaskView{}, err
		}
	}
	task, err := s.tasks.Create(ctx, contracts.CreateTaskRequest{
		RepoPath:         src.RepoPath,
		RepoURL:          src.RepoURL,
		ContextRepos:     src.Context,
		BaseRef:          baseRef,
		Spec:             plan.PlanMd,
		Model:            model,
		IdeaID:           ideaID,
		Integrate:        lifecycle == contracts.LifecycleLegacyIntegrate && src.hasCode(),
		Branch:           branch,
		Units:            units,
		Flow:             flow,
		Risk:             risk,
		Lifecycle:        lifecycle,
		IdeaBranchID:     ideaBranchID,
		ConflictResolver: resolver,
		IdeaExpectedBase: expectedBase,

		UrgentSkipPublishChecks: urgentSkip,
		UrgentSkipBy:            urgentSkipActor,
	})
	if errors.Is(err, circuit.ErrInvalid) {
		return contracts.TaskView{}, invalidf("%v", err)
	}
	if err != nil {
		return contracts.TaskView{}, err
	}
	if ideaBranchID != "" {
		if err := s.reserveIdeaBranch(ctx, q, ideaBranchID, idea.ID, task, baseRef, urgentSkip, now); err != nil {
			return contracts.TaskView{}, err
		}
	}
	if err := s.startImplementation(ctx, q, idea, task, flow, plan.PlanMd, model, warnings, now); err != nil {
		return contracts.TaskView{}, err
	}
	return task, nil
}

// startImplementation records the run that follows task and moves the idea
// to IMPLEMENTING with it.
func (s *Service) startImplementation(ctx context.Context, q *db.Queries, idea db.Story, task contracts.TaskView, flow *contracts.FlowRef, spec, model string, warnings []string, now time.Time) error {
	run, err := s.insertImplementationRun(ctx, q, idea, task, flow, spec, warnings, now)
	if err != nil {
		return err
	}
	p := ideaParams(idea)
	if err := transitionImplementation(&p, contracts.IdeaImplementing, "", now); err != nil {
		return err
	}
	p.LastRunID = run.ID
	if err := q.UpdateStory(ctx, p); err != nil {
		return err
	}
	return q.SetStoryExecution(ctx, db.SetStoryExecutionParams{ID: idea.ID, ExecutionID: task.ID, ExecutionModel: model, UpdatedAt: now})
}

// taskUnits turns the units of the approved plan into the units of the task
// and pins in each one its selection snapshot (snaps, by unit id; see
// selectionSnapshots). A unit of the selection policy runs with the model
// and effort of its selection or not at all: it must be ready, and its model
// allowed. A legacy unit (no snapshot, or a legacy one) without a model, or
// with one that is not allowed, uses model (the model of the execution) and
// leaves a warning for the report; its legacy snapshot records the model it
// ends up with. models lists every distinct model of the task, model first.
func (s *Service) taskUnits(plan []contracts.PlanUnit, model string, snaps map[string]*contracts.SelectionSnapshot) (units []contracts.TaskUnit, models, warnings []string, err error) {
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
		units = append(units, contracts.TaskUnit{ID: u.ID, Title: u.Title, Spec: unitSpec(u), Model: m, Effort: effort, Complexity: u.Complexity, Selection: snap})
	}
	return units, models, warnings, nil
}

// unitSpec is the scope of a unit given to the agent.
func unitSpec(u contracts.PlanUnit) string {
	var b strings.Builder
	if u.Goal != "" {
		fmt.Fprintf(&b, "Goal: %s\n\n", u.Goal)
	}
	if u.ScopeMarkdown != "" {
		b.WriteString(u.ScopeMarkdown)
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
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
func (s *Service) pinFlow(ctx context.Context, ideaID string) (*contracts.FlowRef, error) {
	if s.flows == nil {
		return nil, nil
	}
	ref, err := s.flows.PinIdeaWorkflow(ctx, ideaID)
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
func flowModels(flow *contracts.FlowRef, units []contracts.TaskUnit, model string, models []string) []string {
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
	if len(units) == 0 {
		units = []contracts.TaskUnit{{Model: model}}
	}
	for _, s := range def.Unit {
		if s.Kind != workflowdef.KindAgent {
			continue
		}
		for _, u := range units {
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
func (s *Service) resolveRisk(ctx context.Context, q *db.Queries, idea db.Story, proposed string, flow *contracts.FlowRef) (string, error) {
	risk := proposed
	if risk == "" {
		r, err := q.ResolveSpaceRisk(ctx, idea.SpaceID)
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
