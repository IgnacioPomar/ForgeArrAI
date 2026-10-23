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

// StoryProgress builds how far the development of an idea is. The tasks come
// from the execution task, or before it runs from the approved plan; the
// steps from the flow pinned in the task, or before it runs from the flow
// that would run it. The attempts come from step_attempts, by their own
// identity: the text of a work item id is never read.
func (s *Service) StoryProgress(ctx context.Context, storyID string) (contracts.StoryProgressView, error) {
	q := s.q()
	story, err := q.GetStory(ctx, storyID)
	if store.IsNoRows(err) {
		return contracts.StoryProgressView{}, ErrNotFound
	}
	if err != nil {
		return contracts.StoryProgressView{}, err
	}
	out := contracts.StoryProgressView{StoryID: story.ID, ExecutionID: story.ExecutionID, Executions: []contracts.ProgressExecutionView{}}

	var execution *contracts.ExecutionView
	if story.ExecutionID != "" && s.executions != nil {
		v, err := s.executions.Get(ctx, story.ExecutionID)
		switch {
		case err == nil:
			execution = &v
		case !errors.Is(err, circuit.ErrNotFound):
			return contracts.StoryProgressView{}, err
		}
	}
	if execution == nil {
		out.ExecutionID = ""
	}

	def, flow, err := s.progressFlow(ctx, q, story, execution)
	if err != nil {
		return contracts.StoryProgressView{}, err
	}
	out.Flow = flow

	all, err := q.ListStepAttemptsOfStory(ctx, storyID)
	if err != nil {
		return contracts.StoryProgressView{}, err
	}
	ids := make([]int64, len(all))
	for i, a := range all {
		ids[i] = a.ID
	}
	withLines := map[int64]bool{}
	if len(ids) > 0 {
		rows, err := q.ListStepAttemptsWithEvents(ctx, ids)
		if err != nil {
			return contracts.StoryProgressView{}, err
		}
		for _, id := range rows {
			if id != nil {
				withLines[*id] = true
			}
		}
	}
	pr := progressBuilder{def: def, withLines: withLines}
	if execution != nil {
		pr.risk = execution.Risk
	}
	for _, a := range all {
		switch {
		case a.OperationID != "":
			pr.integration = append(pr.integration, a)
		case execution != nil && a.ExecutionID == execution.ID:
			pr.own = append(pr.own, a)
		}
	}

	tasks, err := s.progressTasks(ctx, q, story, execution)
	if err != nil {
		return contracts.StoryProgressView{}, err
	}
	out.HasExecutions = len(tasks) > 0
	for i, u := range tasks {
		out.Executions = append(out.Executions, pr.execution(execution, i, u))
	}
	out.Parents = progressParents(execution, tasks, out.Executions)
	for _, t := range out.Executions {
		out.Summary.Total++
		if t.Status == contracts.TaskDone {
			out.Summary.Done++
		}
	}
	out.Final = pr.final(execution)
	if execution != nil {
		out.Current = pr.current(execution, out.Executions, out.Final)
	}

	ops, err := q.ListIntegrationOperations(ctx, storyID)
	if err != nil {
		return contracts.StoryProgressView{}, err
	}
	if len(ops) > 0 {
		op := pickOperation(ops)
		out.Integration = pr.operation(execution, op)
		if out.Current == nil {
			out.Current = integrationCurrent(out.Integration)
		}
	}
	return out, nil
}

// progressFlow returns the definition of the flow of the idea: the pinned one
// of its execution task or, before it runs, the one that would run it. The
// definition is nil when there is none (the steps are then empty).
func (s *Service) progressFlow(ctx context.Context, q *db.Queries, story db.Story, execution *contracts.ExecutionView) (*workflowdef.Definition, contracts.ProgressFlow, error) {
	var ref *contracts.FlowRef
	pinned := false
	if execution != nil {
		r, err := s.executions.PinnedFlow(execution.ID)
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
		if r, err := s.flows.PinStoryWorkflow(ctx, story.ID); err == nil {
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

// progressTask is a task of the view before its steps are known.
type progressTask struct {
	id, title, model, effort, commit, status string
	// parentID and parentTitle are those of the Task a Subtask belongs to.
	parentID, parentTitle string
	round                 int
	// complexity is the one of the unit in the approved plan; empty is unknown.
	complexity string
	selection  *contracts.SelectionSnapshot
	legacy     bool
	budget     *contracts.TaskBudgetView
}

// progressTasks lists the tasks in order: those of the execution task, or
// else those of the approved plan.
func (s *Service) progressTasks(ctx context.Context, q *db.Queries, story db.Story, execution *contracts.ExecutionView) ([]progressTask, error) {
	var planned []contracts.PlanTask
	if story.ApprovedPlanVersion != nil {
		plan, err := q.GetPlanVersion(ctx, db.GetPlanVersionParams{StoryID: story.ID, Version: *story.ApprovedPlanVersion})
		if err != nil && !store.IsNoRows(err) {
			return nil, err
		}
		if err == nil {
			planned = contracts.PlanLeaves(planTasks(plan.Tasks))
		}
	}
	complexity := map[string]string{}
	parentTitle := map[string]string{}
	for _, u := range planned {
		complexity[u.ID] = u.Complexity
		if u.Parent != nil {
			parentTitle[u.Parent.ID] = u.Parent.Title
		}
	}
	if execution != nil && len(execution.Tasks) > 0 {
		out := make([]progressTask, len(execution.Tasks))
		for i, u := range execution.Tasks {
			out[i] = progressTask{id: u.ID, title: u.Title, parentID: u.ParentTaskID, parentTitle: parentTitle[u.ParentTaskID], model: u.Model, effort: u.Effort, commit: u.Commit, status: u.Status, round: u.Round, complexity: complexity[u.ID], selection: u.Selection, legacy: u.Legacy, budget: u.Budget}
		}
		return out, nil
	}
	var out []progressTask
	for _, u := range planned {
		pt := progressTask{id: u.ID, title: u.Title, model: u.Model, effort: u.Effort, status: contracts.TaskPending, complexity: u.Complexity}
		if u.Parent != nil {
			pt.parentID, pt.parentTitle = u.Parent.ID, u.Parent.Title
		}
		out = append(out, pt)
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
func attemptsOf(list []db.StepAttempt, task, step string) []db.StepAttempt {
	var out []db.StepAttempt
	for _, a := range list {
		if a.StepID != step {
			continue
		}
		if a.TaskID == task || (task == "" && a.TaskID == contracts.FinalTaskID) {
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

func (b progressBuilder) liveTask(execution *contracts.ExecutionView, i int) bool {
	return execution != nil && execution.Flow != nil && execution.Flow.Stage == string(workflowdef.StageTask) && i == execution.CurrentTask
}

// task builds one task of the view: live steps for the current one, the
// kept ones for a closed one, previewed for a future one (see preview).
func (b progressBuilder) execution(execution *contracts.ExecutionView, i int, u progressTask) contracts.ProgressExecutionView {
	v := contracts.ProgressExecutionView{ID: u.id, Title: u.title, ParentTaskID: u.parentID, Model: u.model, Effort: u.effort, Commit: u.commit, Status: u.status, Round: u.round, Selection: u.selection, Legacy: u.legacy, Budget: u.budget, Steps: []contracts.ProgressStepView{}}
	if b.def == nil {
		return v
	}
	live := b.liveTask(execution, i)
	v.Current = live && u.status != contracts.TaskDone
	var states map[string]string
	closed := u.status == contracts.TaskDone || u.status == contracts.TaskFailed
	switch {
	case live:
		states = stateOf(execution.Flow.Steps, workflowdef.StageTask)
	case execution != nil && i < len(execution.Tasks) && len(execution.Tasks[i].Steps) > 0:
		states = stateOf(execution.Tasks[i].Steps, workflowdef.StageTask)
	}
	var preview map[string]bool
	for _, st := range b.def.StageSteps(workflowdef.StageTask) {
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
			case u.status == contracts.TaskDone:
				status = contracts.ProgressSkipped
			default:
				status = contracts.ProgressPending
			}
		}
		if execution != nil && execution.Pause != nil && execution.Status == contracts.ExecutionWaitingHuman && execution.Pause.Stage != string(workflowdef.StageFinal) &&
			execution.Pause.StepID == st.ID && v.Current {
			status = contracts.ProgressWaiting
		}
		v.Steps = append(v.Steps, b.step(st.ID, string(st.Kind), status, list))
	}
	return v
}

// final builds the block of the final stage, nil when the flow has none.
func (b progressBuilder) final(execution *contracts.ExecutionView) *contracts.ProgressStageView {
	if b.def == nil {
		return nil
	}
	steps := b.def.StageSteps(workflowdef.StageFinal)
	if len(steps) == 0 {
		return nil
	}
	var states map[string]string
	if execution != nil && execution.Flow != nil {
		states = stateOf(execution.Flow.Steps, workflowdef.StageFinal)
	}
	inFinal := execution != nil && execution.Flow != nil && execution.Flow.Stage == string(workflowdef.StageFinal)
	v := &contracts.ProgressStageView{Steps: []contracts.ProgressStepView{}}
	for _, st := range steps {
		status, ok := states[st.ID]
		if !ok {
			status = contracts.ProgressPending
		}
		if inFinal && execution.Status == contracts.ExecutionWaitingHuman && execution.Pause != nil && execution.Pause.Stage == string(workflowdef.StageFinal) && execution.Pause.StepID == st.ID {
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
func (b progressBuilder) current(execution *contracts.ExecutionView, executions []contracts.ProgressExecutionView, final *contracts.ProgressStageView) *contracts.ProgressCurrent {
	type place struct {
		stage, execution string
		steps            []contracts.ProgressStepView
	}
	var places []place
	for _, t := range executions {
		if t.Current {
			places = append(places, place{contracts.ProgressStageTask, t.ID, t.Steps})
		}
	}
	if final != nil && execution.Flow != nil && execution.Flow.Stage == string(workflowdef.StageFinal) {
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
					return &contracts.ProgressCurrent{Stage: p.stage, ExecutionID: p.execution, StepID: st.ID, AttemptID: latest(st.Attempts), Attention: attention.attention}
				}
			}
		}
	}
	return nil
}

// operation builds the steps of an integration operation from its attempts,
// in the order they were first made. A step is running while its latest
// attempt is open, failed when that attempt's execution failed.
func (b progressBuilder) operation(execution *contracts.ExecutionView, op db.IntegrationOperation) *contracts.ProgressIntegration {
	v := &contracts.ProgressIntegration{OperationID: op.ID, Status: op.Status, Steps: []contracts.ProgressStepView{}}
	failedItems := map[string]bool{}
	if execution != nil {
		for _, e := range execution.Attempts {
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
func (b progressBuilder) preview(u progressTask) map[string]bool {
	skipped := map[string]bool{}
	steps := map[string]workflowdef.StepState{}
	st := workflowdef.State{Steps: steps, Stage: workflowdef.StageTask, Risk: b.risk, Complexity: u.complexity, Facts: map[workflowdef.Predicate]bool{}}
	for range b.def.StageSteps(workflowdef.StageTask) {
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

// progressParents are the Tasks split into Subtasks of the view, in the order
// of their first Subtask. Once the execution knows a Task its status is that
// of its branch and merge; before, it follows its Subtasks.
func progressParents(execution *contracts.ExecutionView, tasks []progressTask, leaves []contracts.ProgressExecutionView) []contracts.ProgressParentView {
	var out []contracts.ProgressParentView
	for i, u := range tasks {
		if u.parentID == "" || (i > 0 && tasks[i-1].parentID == u.parentID) {
			continue
		}
		p := contracts.ProgressParentView{ID: u.parentID, Title: u.parentTitle, Status: contracts.ParentTaskPending}
		if p.Title == "" {
			p.Title = u.parentID
		}
		for j := i; j < len(tasks) && tasks[j].parentID == u.parentID; j++ {
			if leaves[j].Status != contracts.TaskPending {
				p.Status = contracts.ParentTaskOpen
			}
		}
		if execution != nil {
			if e := execution.ParentTask(u.parentID); e != nil {
				p.Status, p.Branch, p.MergeCommit = e.Status, e.Branch, e.MergeCommit
			}
		}
		out = append(out, p)
	}
	return out
}
