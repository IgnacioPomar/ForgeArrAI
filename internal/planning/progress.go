package planning

import (
	"context"
	"errors"

	"dor/internal/circuit"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// IdeaProgress builds how far the development of an idea is. The tasks come
// from the execution task, or before it runs from the approved plan; the
// steps from the flow pinned in the task, or before it runs from the flow
// that would run it. The attempts come from step_attempts, by their own
// identity: the text of a work item id is never read.
func (s *Service) IdeaProgress(ctx context.Context, ideaID string) (contracts.IdeaProgressView, error) {
	q := s.q()
	idea, err := q.GetStory(ctx, ideaID)
	if store.IsNoRows(err) {
		return contracts.IdeaProgressView{}, ErrNotFound
	}
	if err != nil {
		return contracts.IdeaProgressView{}, err
	}
	out := contracts.IdeaProgressView{IdeaID: idea.ID, TaskID: idea.ExecutionID, Tasks: []contracts.ProgressTaskView{}}

	var task *contracts.TaskView
	if idea.ExecutionID != "" && s.tasks != nil {
		v, err := s.tasks.Get(ctx, idea.ExecutionID)
		switch {
		case err == nil:
			task = &v
		case !errors.Is(err, circuit.ErrNotFound):
			return contracts.IdeaProgressView{}, err
		}
	}
	if task == nil {
		out.TaskID = ""
	}

	def, flow, err := s.progressFlow(ctx, q, idea, task)
	if err != nil {
		return contracts.IdeaProgressView{}, err
	}
	out.Flow = flow

	all, err := q.ListStepAttemptsOfStory(ctx, ideaID)
	if err != nil {
		return contracts.IdeaProgressView{}, err
	}
	ids := make([]int64, len(all))
	for i, a := range all {
		ids[i] = a.ID
	}
	withLines := map[int64]bool{}
	if len(ids) > 0 {
		rows, err := q.ListStepAttemptsWithEvents(ctx, ids)
		if err != nil {
			return contracts.IdeaProgressView{}, err
		}
		for _, id := range rows {
			if id != nil {
				withLines[*id] = true
			}
		}
	}
	pr := progressBuilder{def: def, withLines: withLines}
	if task != nil {
		pr.risk = task.Risk
	}
	for _, a := range all {
		switch {
		case a.OperationID != "":
			pr.integration = append(pr.integration, a)
		case task != nil && a.ExecutionID == task.ID:
			pr.own = append(pr.own, a)
		}
	}

	units, err := s.progressUnits(ctx, q, idea, task)
	if err != nil {
		return contracts.IdeaProgressView{}, err
	}
	out.HasTasks = len(units) > 0
	for i, u := range units {
		out.Tasks = append(out.Tasks, pr.task(task, i, u))
	}
	for _, t := range out.Tasks {
		out.Summary.Total++
		if t.Status == contracts.UnitDone {
			out.Summary.Done++
		}
	}
	out.Final = pr.final(task)
	if task != nil {
		out.Current = pr.current(task, out.Tasks, out.Final)
	}

	ops, err := q.ListIntegrationOperations(ctx, ideaID)
	if err != nil {
		return contracts.IdeaProgressView{}, err
	}
	if len(ops) > 0 {
		op := pickOperation(ops)
		out.Integration = pr.operation(task, op)
		if out.Current == nil {
			out.Current = integrationCurrent(out.Integration)
		}
	}
	return out, nil
}

// progressFlow returns the definition of the flow of the idea: the pinned one
// of its execution task or, before it runs, the one that would run it. The
// definition is nil when there is none (the steps are then empty).
func (s *Service) progressFlow(ctx context.Context, q *db.Queries, idea db.Story, task *contracts.TaskView) (*workflowdef.Definition, contracts.ProgressFlow, error) {
	var ref *contracts.FlowRef
	pinned := false
	if task != nil {
		r, err := s.tasks.PinnedFlow(task.ID)
		if err != nil && !errors.Is(err, circuit.ErrNotFound) {
			return nil, contracts.ProgressFlow{}, err
		}
		if r != nil && len(r.Definition) > 0 {
			ref, pinned = r, true
		}
	}
	if ref == nil && s.flows != nil {
		// Not executed yet, or a task without a pinned flow (an old one): the
		// flow that would run the idea, not pinned. No flow that can run is
		// not an error, the view just has no steps.
		if r, err := s.flows.PinIdeaWorkflow(ctx, idea.ID); err == nil {
			ref = &r
		}
	}
	if ref == nil {
		return nil, contracts.ProgressFlow{}, nil
	}
	def, err := workflowdef.Parse(ref.Definition)
	if err != nil {
		return nil, contracts.ProgressFlow{}, nil
	}
	return &def, contracts.ProgressFlow{FlowID: ref.FlowID, Name: ref.Name, Version: ref.Version, Pinned: pinned}, nil
}

// progressUnit is a task of the view before its steps are known.
type progressUnit struct {
	id, title, model, effort, commit, status string
	round                                    int
	// complexity is the one of the unit in the approved plan; empty is unknown.
	complexity string
	selection  *contracts.SelectionSnapshot
	legacy     bool
	budget     *contracts.UnitBudgetView
}

// progressUnits lists the tasks in order: those of the execution task, or
// else those of the approved plan.
func (s *Service) progressUnits(ctx context.Context, q *db.Queries, idea db.Story, task *contracts.TaskView) ([]progressUnit, error) {
	var planned []contracts.PlanUnit
	if idea.ApprovedPlanVersion != nil {
		plan, err := q.GetPlanVersion(ctx, db.GetPlanVersionParams{StoryID: idea.ID, Version: *idea.ApprovedPlanVersion})
		if err != nil && !store.IsNoRows(err) {
			return nil, err
		}
		if err == nil {
			planned = planUnits(plan.Tasks)
		}
	}
	complexity := map[string]string{}
	for _, u := range planned {
		complexity[u.ID] = u.Complexity
	}
	if task != nil && len(task.Units) > 0 {
		out := make([]progressUnit, len(task.Units))
		for i, u := range task.Units {
			out[i] = progressUnit{id: u.ID, title: u.Title, model: u.Model, effort: u.Effort, commit: u.Commit, status: u.Status, round: u.Round, complexity: complexity[u.ID], selection: u.Selection, legacy: u.Legacy, budget: u.Budget}
		}
		return out, nil
	}
	var out []progressUnit
	for _, u := range planned {
		out = append(out, progressUnit{id: u.ID, title: u.Title, model: u.Model, effort: u.Effort, status: contracts.UnitPending, complexity: u.Complexity})
	}
	return out, nil
}

// pickOperation is the operation in flight or else the latest (ops come
// newest first).
func pickOperation(ops []db.IntegrationOperation) db.IntegrationOperation {
	for _, o := range ops {
		if !integrationOperationEnded(o.Status) {
			return o
		}
	}
	return ops[0]
}

func integrationOperationEnded(status string) bool {
	switch status {
	case "preparing", "resolving", "ready", "publishing":
		return false
	}
	return true
}

type progressBuilder struct {
	def       *workflowdef.Definition
	withLines map[int64]bool
	// risk is the risk of the execution task; empty before it runs.
	risk        string
	own         []db.StepAttempt // of the execution task, outside operations
	integration []db.StepAttempt // of any operation
}

// attemptsOf are the attempts of a step of a unit, oldest first. The final
// stage works in the unit "final" or in none.
func attemptsOf(list []db.StepAttempt, unit, step string) []db.StepAttempt {
	var out []db.StepAttempt
	for _, a := range list {
		if a.StepID != step {
			continue
		}
		if a.TaskID == unit || (unit == "" && a.TaskID == contracts.FinalUnitID) {
			out = append(out, a)
		}
	}
	return out
}

func (b progressBuilder) step(id, kind, status string, list []db.StepAttempt) contracts.ProgressStepView {
	v := contracts.ProgressStepView{ID: id, Kind: kind, Status: status, Attempts: make([]contracts.StepAttemptView, 0, len(list))}
	for _, a := range list {
		v.Attempts = append(v.Attempts, stepAttemptView(a))
		v.HasTranscript = v.HasTranscript || b.withLines[a.ID]
	}
	return v
}

func flowStatus(s string) string {
	switch workflowdef.StepStatus(s) {
	case workflowdef.StepRunning:
		return contracts.ProgressRunning
	case workflowdef.StepDone:
		return contracts.ProgressDone
	case workflowdef.StepFailed:
		return contracts.ProgressFailed
	case workflowdef.StepSkipped:
		return contracts.ProgressSkipped
	}
	return contracts.ProgressPending
}

// stateOf indexes the states of the steps of a stage.
func stateOf(steps []contracts.FlowStepView, stage workflowdef.Stage) map[string]string {
	m := map[string]string{}
	for _, st := range steps {
		if st.Stage == string(stage) {
			m[st.ID] = flowStatus(st.Status)
		}
	}
	return m
}

func (b progressBuilder) liveUnit(task *contracts.TaskView, i int) bool {
	return task != nil && task.Flow != nil && task.Flow.Stage == string(workflowdef.StageUnit) && i == task.CurrentUnit
}

// task builds one task of the view: live steps for the current one, the
// kept ones for a closed one, previewed for a future one (see preview).
func (b progressBuilder) task(task *contracts.TaskView, i int, u progressUnit) contracts.ProgressTaskView {
	v := contracts.ProgressTaskView{ID: u.id, Title: u.title, Model: u.model, Effort: u.effort, Commit: u.commit, Status: u.status, Round: u.round, Selection: u.selection, Legacy: u.legacy, Budget: u.budget, Steps: []contracts.ProgressStepView{}}
	if b.def == nil {
		return v
	}
	live := b.liveUnit(task, i)
	v.Current = live && u.status != contracts.UnitDone
	var states map[string]string
	closed := u.status == contracts.UnitDone || u.status == contracts.UnitFailed
	switch {
	case live:
		states = stateOf(task.Flow.Steps, workflowdef.StageUnit)
	case task != nil && i < len(task.Units) && len(task.Units[i].Steps) > 0:
		states = stateOf(task.Units[i].Steps, workflowdef.StageUnit)
	}
	var preview map[string]bool
	for _, st := range b.def.StageSteps(workflowdef.StageUnit) {
		list := attemptsOf(b.own, u.id, st.ID)
		status, ok := states[st.ID]
		if !ok {
			// Nothing kept (an old task) or a future task. A closed task
			// ran what has attempts; the rest was not needed.
			switch {
			case !closed:
				status = contracts.ProgressPending
				if preview == nil {
					preview = b.preview(u)
				}
				if preview[st.ID] {
					status = contracts.ProgressSkipped
				}
			case len(list) > 0:
				status = contracts.ProgressDone
			case u.status == contracts.UnitDone:
				status = contracts.ProgressSkipped
			default:
				status = contracts.ProgressPending
			}
		}
		if task != nil && task.Pause != nil && task.Status == contracts.TaskWaitingHuman && task.Pause.Stage != string(workflowdef.StageFinal) &&
			task.Pause.StepID == st.ID && v.Current {
			status = contracts.ProgressWaiting
		}
		v.Steps = append(v.Steps, b.step(st.ID, string(st.Kind), status, list))
	}
	return v
}

// final builds the block of the final stage, nil when the flow has none.
func (b progressBuilder) final(task *contracts.TaskView) *contracts.ProgressStageView {
	if b.def == nil {
		return nil
	}
	steps := b.def.StageSteps(workflowdef.StageFinal)
	if len(steps) == 0 {
		return nil
	}
	var states map[string]string
	if task != nil && task.Flow != nil {
		states = stateOf(task.Flow.Steps, workflowdef.StageFinal)
	}
	inFinal := task != nil && task.Flow != nil && task.Flow.Stage == string(workflowdef.StageFinal)
	v := &contracts.ProgressStageView{Steps: []contracts.ProgressStepView{}}
	for _, st := range steps {
		status, ok := states[st.ID]
		if !ok {
			status = contracts.ProgressPending
		}
		if inFinal && task.Status == contracts.TaskWaitingHuman && task.Pause != nil && task.Pause.Stage == string(workflowdef.StageFinal) && task.Pause.StepID == st.ID {
			status = contracts.ProgressWaiting
		}
		v.Steps = append(v.Steps, b.step(st.ID, string(st.Kind), status, attemptsOf(b.own, "", st.ID)))
	}
	v.Status = aggregate(v.Steps)
	return v
}

// aggregate is the status of a block of steps.
func aggregate(steps []contracts.ProgressStepView) string {
	done, started := 0, false
	status := contracts.ProgressPending
	for _, s := range steps {
		switch s.Status {
		case contracts.ProgressFailed:
			return contracts.ProgressFailed
		case contracts.ProgressWaiting:
			status = contracts.ProgressWaiting
		case contracts.ProgressRunning:
			if status != contracts.ProgressWaiting {
				status = contracts.ProgressRunning
			}
		case contracts.ProgressDone, contracts.ProgressSkipped:
			done++
			started = true
		}
	}
	switch {
	case status != contracts.ProgressPending:
		return status
	case len(steps) > 0 && done == len(steps):
		return contracts.ProgressDone
	case started:
		return contracts.ProgressRunning
	}
	return status
}

// latest is the id of the attempt to point at: the open one, else the last.
func latest(list []contracts.StepAttemptView) int64 {
	var id int64
	for _, a := range list {
		if a.EndedAt == nil {
			return a.ID
		}
		id = a.ID
	}
	return id
}

// current is the step that runs, waits for a person or failed in the stages
// of the task. nil when the task is at no step.
func (b progressBuilder) current(task *contracts.TaskView, tasks []contracts.ProgressTaskView, final *contracts.ProgressStageView) *contracts.ProgressCurrent {
	type place struct {
		stage, task string
		steps       []contracts.ProgressStepView
	}
	var places []place
	for _, t := range tasks {
		if t.Current {
			places = append(places, place{contracts.ProgressStageUnit, t.ID, t.Steps})
		}
	}
	if final != nil && task.Flow != nil && task.Flow.Stage == string(workflowdef.StageFinal) {
		places = append(places, place{contracts.ProgressStageFinal, "", final.Steps})
	}
	for _, attention := range []struct{ status, attention string }{
		{contracts.ProgressWaiting, contracts.AttentionPaused},
		{contracts.ProgressFailed, contracts.AttentionFailed},
		{contracts.ProgressRunning, contracts.AttentionNone},
	} {
		for _, p := range places {
			for _, st := range p.steps {
				if st.Status == attention.status {
					return &contracts.ProgressCurrent{Stage: p.stage, TaskID: p.task, StepID: st.ID, AttemptID: latest(st.Attempts), Attention: attention.attention}
				}
			}
		}
	}
	return nil
}

// operation builds the steps of an integration operation from its attempts,
// in the order they were first made. A step is running while its latest
// attempt is open, failed when that attempt's execution failed.
func (b progressBuilder) operation(task *contracts.TaskView, op db.IntegrationOperation) *contracts.ProgressIntegration {
	v := &contracts.ProgressIntegration{OperationID: op.ID, Status: op.Status, Steps: []contracts.ProgressStepView{}}
	failedItems := map[string]bool{}
	if task != nil {
		for _, e := range task.Executions {
			if e.Operation == op.ID && e.Status == "failed" {
				failedItems[e.WorkItemID] = true
			}
		}
	}
	var order []string
	byStep := map[string][]db.StepAttempt{}
	for _, a := range b.integration {
		if a.OperationID != op.ID {
			continue
		}
		if _, seen := byStep[a.StepID]; !seen {
			order = append(order, a.StepID)
		}
		byStep[a.StepID] = append(byStep[a.StepID], a)
	}
	for _, id := range order {
		list := byStep[id]
		last := list[len(list)-1]
		status := contracts.ProgressDone
		switch {
		case last.EndedAt == nil:
			status = contracts.ProgressRunning
		case failedItems[last.WorkItemID]:
			status = contracts.ProgressFailed
		}
		v.Steps = append(v.Steps, b.step(id, "", status, list))
	}
	return v
}

// integrationCurrent is the point of the integration: the step that runs, or
// the last that failed.
func integrationCurrent(in *contracts.ProgressIntegration) *contracts.ProgressCurrent {
	for i := len(in.Steps) - 1; i >= 0; i-- {
		st := in.Steps[i]
		switch st.Status {
		case contracts.ProgressRunning:
			return &contracts.ProgressCurrent{Stage: contracts.ProgressStageIntegration, StepID: st.ID, AttemptID: latest(st.Attempts), Attention: contracts.AttentionNone}
		case contracts.ProgressFailed:
			return &contracts.ProgressCurrent{Stage: contracts.ProgressStageIntegration, StepID: st.ID, AttemptID: latest(st.Attempts), Attention: contracts.AttentionFailed}
		}
	}
	return nil
}

// preview finds the steps of a unit that has not started whose predicate is
// already false with what is known of it (the risk of the task and the
// complexity of the unit), assuming the steps before them pass. A predicate
// that needs facts only the execution gives (tests, changed files, the risk
// of the unit) is not evaluable: its step stays pending, like the circuit
// does until it can decide.
func (b progressBuilder) preview(u progressUnit) map[string]bool {
	skipped := map[string]bool{}
	steps := map[string]workflowdef.StepState{}
	st := workflowdef.State{Steps: steps, Stage: workflowdef.StageUnit, Risk: b.risk, Complexity: u.complexity, Facts: map[workflowdef.Predicate]bool{}}
	for range b.def.StageSteps(workflowdef.StageUnit) {
		ev := workflowdef.Evaluate(*b.def, st)
		if len(ev.Satisfied) == 0 && len(ev.Ready) == 0 {
			break
		}
		for _, id := range ev.Satisfied {
			steps[id] = workflowdef.StepState{Status: workflowdef.StepSkipped}
			skipped[id] = true
		}
		for _, id := range ev.Ready {
			steps[id] = workflowdef.StepState{Status: workflowdef.StepDone}
		}
	}
	return skipped
}
